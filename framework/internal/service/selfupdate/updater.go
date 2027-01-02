package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	coreupd "github.com/kitsunium/sdk/framework/internal/core/selfupdate"
	"github.com/kitsunium/sdk/internal/kernel/errs"
	"github.com/kitsunium/sdk/pkg/v1/clock"
	"github.com/kitsunium/sdk/pkg/v1/data/semver"
)

// Service constants for GitHub API, versioning, and file operations.
const (
	// apiURL is the GitHub releases API endpoint for latest stable release.
	apiURL string = "https://api.github.com/repos/%s/%s/releases/latest"
	// releasesURL is the GitHub releases API endpoint for all releases.
	releasesURL string = "https://api.github.com/repos/%s/%s/releases"
	// releaseByTagURL is the GitHub API endpoint for a specific release tag.
	releaseByTagURL string = "https://api.github.com/repos/%s/%s/releases/tags/%s"
	// downloadURL is the release asset download URL pattern.
	downloadURL string = "https://github.com/%s/%s/releases/download/%s/%s"
	// httpTimeout is the timeout for HTTP requests.
	httpTimeout time.Duration = 30 * time.Second
	// executablePerm is the permission for executable files.
	executablePerm os.FileMode = 0o755
	// CandidateListSentinel is the sentinel value for --candidate without a tag.
	CandidateListSentinel string = "__list__"
)

// stringFunc is a type for functions returning a string.
type stringFunc = func() string

// Package-level variables for errors and platform detection.
var (
	//: Enable platform-specific binary name selection at download time.
	runtimeGOOS stringFunc = func() string { return runtime.GOOS }
	//: Enable platform-specific binary name selection at download time.
	runtimeGOARCH stringFunc = func() string { return runtime.GOARCH }
)

// Service replaces the running binary with a signed release of the product its
// SourceValue names: a newer one by itself, or the one its caller names.
// It manages version checking via GitHub API and binary replacement.
// goos/goarch are captured at construction time so the per-platform asset
// resolution (`getBinaryName`, `getArchiveSuffix`, `innerBinaryName`) is
// stable per-instance — tests can construct a literal with explicit values
// instead of mutating package-level `runtimeGOOS`/`runtimeGOARCH` (which
// would race under t.Parallel).
type Service struct {
	version string
	goos    string
	goarch  string
	client  Getter
	fs      FileSystem
	copier  Copier
	// elevate replaces execPath with tmpPath when the plain rename in
	// finalizeReplacement fails with a permission error — the same
	// non-interactive sudo escalation the devcontainer installer scripts
	// use for a root-owned install directory. Swappable so tests can
	// exercise both outcomes without shelling out to a real sudo.
	//
	// The default is guardedSudoMove, NOT sudoMove: escalation requires an
	// explicit opt-in (see elevation.go).
	elevate func(tmpPath, execPath string) error
	// src says which project's releases this binary updates itself from. It
	// carries what the source implementation kept as package constants, which
	// is precisely what made that implementation serve exactly one product.
	src SourceValue
	// vendorKey is the ed25519 public half every release must be signed
	// with, set via WithVendorKey. Empty by default, and an empty key
	// refuses every install rather than skipping verification — see
	// signature.go for why that direction is the only safe one.
	vendorKey ed25519.PublicKey
	// vendorKeys are the keys a release may be signed with, in order, the
	// first of them vendorKey (keys.go, ADR 0150); domain is the signature
	// domain; clock is what the signed expiry is read against — pkg/v1/clock's
	// system clock when nil, a manual one in a suite (ADR 0158 §2).
	vendorKeys []ed25519.PublicKey
	domain     string
	clock      clock.Clock
	// waiter is what the pauses of replace.go wait on, the system clock when
	// nil; separate from clock, which only has to tell the time.
	waiter clock.Waiter
	// probe is what a replacement must answer before it stands (probe.go).
	probe probeSpec
	// companions are the archive members replaced with the binary when they
	// are installed beside it (companions.go).
	companions []string
	// automatic is WithAutomaticConsent's (consent_product.go).
	automatic bool
}

// NewService creates a new updater instance.
//
// The returned Service carries NO vendor key and therefore installs nothing:
// callers chain `.WithVendorKey(...)` with the build's linked-in anchor. That
// is deliberate — see WithVendorKey in signature.go.
func NewService(version string, src SourceValue) *Service {
	//: Initialize updater with the redirect-bounded release HTTP client.
	return &Service{
		version: version,
		src:     src,
		//: Snapshot the host platform once at construction so parallel
		//: tests that mutate runtimeGOOS/GOARCH don't race with this Service.
		goos:   runtimeGOOS(),
		goarch: runtimeGOARCH(),
		//: Not http.DefaultClient's policy: ten hops and an allowed
		//: https->http downgrade are not bounds anyone chose for a path that
		//: ends in chmod 0755 over the running binary. See transport.go.
		client:  newReleaseHTTPClient(),
		fs:      osFileSystem{},
		copier:  stdIOCopier{},
		elevate: src.guardedSudoMove,
	}
}

// NewUpdaterWithDeps creates an updater with custom dependencies for testing.
//
// A nil fs or copier is LEGAL and several callers rely on it: a test that only
// exercises the network path has nothing to inject for the filesystem, and the
// Service never reaches those fields on that path.
//
// This used to call validateDeps and discard its result — a validation whose
// answer nobody read, which is worse than none because the call site reads as a
// guarantee. The function is deleted rather than promoted to a panic or an
// error return: the nil callers are correct, so there is nothing to reject.
func NewUpdaterWithDeps(version string, src SourceValue, client Getter, fs FileSystem, copier Copier) *Service {
	//: Return configured updater instance with injected dependencies
	return &Service{
		version: version,
		src:     src,
		goos:    runtimeGOOS(),
		goarch:  runtimeGOARCH(),
		client:  client,
		fs:      fs,
		copier:  copier,
		elevate: src.guardedSudoMove,
	}
}

// CheckForUpdate checks if an update is available.
func (u *Service) CheckForUpdate() (info UpdateValue, checkErr error) {
	//: Prevent update checks for development builds.
	if u.version == "" || u.version == "dev" {
		//: Return sentinel error to signal dev build.
		return UpdateValue{CurrentVersion: u.version}, coreupd.DevBuild
	}

	// Fetch latest version from GitHub API
	latest, err := u.getLatestVersion()
	//: Propagate API errors to caller.
	if err != nil {
		//: Return error with current version context.
		return UpdateValue{CurrentVersion: u.version}, err
	}

	// Compare versions to determine if update is available
	available := u.isNewer(latest)

	//: Return full result to caller for decision-making.
	return UpdateValue{
		Available:      available,
		CurrentVersion: u.version,
		LatestVersion:  latest,
	}, nil
}

// Upgrade downloads and applies the latest version.
func (u *Service) Upgrade() (info UpdateValue, upgradeErr error) {
	// Check for available updates first
	info, err := u.CheckForUpdate()
	//: Propagate check errors to caller.
	if err != nil {
		//: Return check error without attempting download.
		return info, err
	}

	//: Skip download if no newer version is available.
	if !info.Available {
		//: Return success with current version unchanged.
		return info, nil
	}

	// Download and replace binary with new version
	err = u.downloadAndReplace(info.LatestVersion, nil)
	//: Propagate download errors to caller.
	if err != nil {
		//: Return error from download/replace operation.
		return info, err
	}

	//: Return successful upgrade info.
	return info, nil
}

// repoForTag resolves which distribution repository serves a given tag.
// Prereleases (what rc.yml produces) stay in the private source; everything
// else is a stable release and lives in the public mirror.
//
// The test is the SemVer prerelease component, not a bare hyphen: build
// metadata may legitimately contain one, so `v1.45.2+mirror-build.1` is a
// stable tag that a substring check would misroute to the private repo and
// then 404 on.
func (u *Service) repoForTag(tag string) string {
	//: The prerelease component is the only marker separating the channels.
	if semver.Prerelease(normalizeVersion(tag)) != "" {
		//: Release candidate — private source repository.
		return u.src.candidateRepo()
	}
	//: Stable release — public mirror.
	return u.src.StableRepo
}

// getLatestVersion fetches the latest release version from GitHub.
func (u *Service) getLatestVersion() (latest string, getErr error) {
	// Build API URL for latest release
	url := fmt.Sprintf(apiURL, u.src.Owner, u.src.StableRepo)
	// Make HTTP request to GitHub API
	resp, err := u.client.Get(url)
	//: Propagate network errors to caller.
	if err != nil {
		//: Carry the sentinel, like every other transport failure on this
		//: path: a caller retries a reset connection and gives up on a 404.
		return "", classify(coreupd.DownloadFailed, err, errs.String("query", "latest_release"))
	}
	defer func() {
		//: Prevent resource leak from unclosed response.
		if cerr := resp.Body.Close(); cerr != nil {
			log.Printf("close response body: %v", cerr)
		}
	}()

	//: Fail fast on HTTP errors before parsing.
	if resp.StatusCode != http.StatusOK {
		//: Return error indicating API request failure.
		return "", refuse(coreupd.UnexpectedStatus,
			errs.String("query", "latest_release"),
			errs.Int("status", resp.StatusCode))
	}

	// Parse JSON response under a read cap (an unbounded json.Decoder let
	// the endpoint choose how much memory this process spends).
	var release releaseInfo
	//: Decode response body into release structure.
	if err := decodeJSONBody(resp.Body, maxAPIBodyBytes, &release,
		errs.String("query", "latest_release")); err != nil {
		//: Bare bubble — decodeJSONBody classified it and carries the query.
		return "", err
	}

	//: Return extracted version tag to caller.
	return release.TagName, nil
}

// isNewer checks if the given version is newer than current.
func (u *Service) isNewer(latest string) bool {
	// Normalize both versions for semver comparison
	current := normalizeVersion(u.version)
	remote := normalizeVersion(latest)

	//: Skip comparison if either version is malformed.
	if !semver.IsValid(current) || !semver.IsValid(remote) {
		//: Return false to be conservative (don't upgrade with invalid version).
		return false
	}

	//: Use semver comparison to determine upgrade path.
	return semver.Compare(remote, current) > 0
}

// normalizeVersion ensures a version string has the required "v" prefix.
func normalizeVersion(v string) string {
	//: Ensure version has v prefix for semver compatibility.
	if !strings.HasPrefix(v, "v") {
		//: Add prefix when missing.
		return "v" + v
	}

	//: Return as-is when already prefixed.
	return v
}

// downloadAndReplace downloads the new release archive, AUTHENTICATES it
// (vendor signature over checksums.txt, then the archive's SHA-256 against
// that manifest), extracts the inner binary and atomically replaces the
// current executable.
//
// The update is refused — with nothing extracted and nothing written — when
// authenticity cannot be proven (coreupd.NoVendorKey / coreupd.SignatureMissing /
// coreupd.SignatureInvalid) or integrity cannot (coreupd.ChecksumMissing /
// coreupd.ChecksumMismatch).
func (u *Service) downloadAndReplace(version string, ready func() error) error {
	//: Refuse before spending a download the result can never be used for.
	//: An unanchored build cannot authenticate anything, and finding that
	//: out after 30MB is a poor way to say so.
	if err := u.canAuthenticate(version); err != nil {
		//: Bare bubble — canAuthenticate names the tag.
		return err
	}

	resp, err := u.downloadBinary(version)
	//: Propagate download errors without attempting replacement.
	if err != nil {
		//: Bare bubble — downloadBinary already wraps with context.
		return err
	}
	defer func() {
		//: Prevent resource leak from unclosed response.
		if cerr := resp.Body.Close(); cerr != nil {
			log.Printf("close response body: %v", cerr)
		}
	}()

	execPath, err := u.resolveExecutablePath()
	//: Propagate path resolution errors.
	if err != nil {
		//: Bare bubble — resolveExecutablePath wraps with operation context.
		return err
	}

	// Buffer the whole archive (size-capped) so its SHA-256 can be checked
	// against the release checksums.txt BEFORE any extraction code touches
	// the bytes. Archives are ~10-30MB so the in-memory buffer is acceptable
	// (the zip path already required full buffering for ReaderAt anyway).
	archive, err := bufferArchive(resp.Body, maxArchiveBytes)
	//: Propagate buffering failures (read error or over-cap refusal).
	if err != nil {
		//: Bare bubble — bufferArchive wraps with phase context.
		return err
	}

	//: CWE-494 gate, in order: the vendor's detached signature over
	//: checksums.txt FIRST, then the archive digest against that now-trusted
	//: manifest. Nothing below this line runs on an unauthenticated archive.
	if err := u.verifyArchive(version, archive); err != nil {
		//: Bare bubble — verifyArchive names the asset, the tag and the phase.
		return err
	}

	//: A companion installed beside the binary is replaced with it, from these
	//: same verified bytes, as one set (companions.go).
	installed, err := u.installedCompanions(execPath)
	//: A companion whose installed path cannot be resolved stops the set.
	if err != nil {
		//: Bare bubble — installedCompanions names the path.
		return err
	}
	//: Only a companion that is installed turns the replacement into a set.
	if len(installed) > 0 {
		//: Bare bubble — replaceSet classifies every step it runs.
		return u.replaceSet(archive, execPath, installed, ready)
	}

	// Extract the inner binary from the verified archive bytes.
	binReader, cleanup, err := u.openInnerBinary(bytes.NewReader(archive))
	//: Extract pipeline failure — wrap to identify the phase in operator logs.
	if err != nil {
		//: Origin wins — openInnerBinary already classified what went wrong,
		//: and the sentinel named here is only the fallback that keeps this
		//: total if a future opener ever returns an untyped error.
		return classify(ArchiveUnreadable, err, errs.String("stage", "extract"))
	}
	defer cleanup()

	//: Stream extracted binary to temp file and atomically replace executable.
	return u.writeAndReplaceBinary(binReader, execPath, ready)
}

// openInnerBinary returns a reader over the product executable contained
// in the downloaded release archive. Returned cleanup must always be called
// (uses no-op when there's nothing to close). The reader is single-use.
func (u *Service) openInnerBinary(body io.Reader) (binary io.Reader, cleanup func(), openErr error) {
	//: The product binary is the archive member named after the product.
	return u.openMember(body, u.innerBinaryName())
}

// openMember returns a reader over the regular file named want inside the
// release archive, in this platform's archive format: the product binary, or
// a companion WithCompanions declared. Returned cleanup must always be called.
func (u *Service) openMember(body io.Reader, want string) (member io.Reader, cleanup func(), openErr error) {
	suffix := u.getArchiveSuffix()
	//: Two-way archive dispatch — linux/darwin → tar.gz, windows → zip.
	switch suffix {
	//: tar.gz path streams via gzip.NewReader + tar.NewReader.
	case "tar.gz":
		//: Delegate to the streaming opener; caller owns the cleanup.
		return openFromTarGz(body, want)
	//: zip path buffers in memory because archive/zip requires ReaderAt.
	case "zip":
		//: Delegate to the buffered opener; caller owns the cleanup.
		return openFromZip(body, want)
	//: Default — defence-in-depth for an unexpected suffix.
	default:
		//: Defence-in-depth — getArchiveSuffix only emits tar.gz / zip today.
		return nil, func() {}, refuse(coreupd.UnknownArchive, errs.String("format", suffix))
	}
}

// openFromTarGz walks a gzip-compressed tar stream and returns a reader over
// the first regular file whose basename matches want. The tar Reader is bound
// to the current entry; reading past EntrySize returns io.EOF.
func openFromTarGz(body io.Reader, want string) (binary io.Reader, cleanup func(), openErr error) {
	gz, err := gzip.NewReader(body)
	//: Malformed gzip stream is a hard failure — no partial recovery.
	if err != nil {
		//: Return a no-op cleanup so the caller's `defer cleanup()` is safe.
		return nil, func() {}, classify(ArchiveUnreadable, err,
			errs.String("stage", "open_gzip"),
			errs.String("format", "tar.gz"))
	}
	tarReader := tar.NewReader(gz)
	//: Walk every entry until we find a regular file with the wanted basename.
	for {
		hdr, err := tarReader.Next()
		//: io.EOF means the archive is exhausted without a match.
		if errors.Is(err, io.EOF) {
			//: Walked the full archive without finding the inner binary.
			closeBestEffort(gz, "gzip reader")
			//: Raise the sentinel so callers can `errors.Is` for the missing-entry case.
			return nil, func() {}, refuse(coreupd.BinaryNotInArchive,
				errs.String("want", want),
				errs.String("format", "tar.gz"))
		}
		//: Any other error indicates a corrupt tar stream — abort.
		if err != nil {
			//: Corrupt tar stream — abort.
			closeBestEffort(gz, "gzip reader")
			//: Wrap with phase context so operators can identify the stage.
			return nil, func() {}, classify(ArchiveUnreadable, err,
				errs.String("stage", "read_tar"),
				errs.String("format", "tar.gz"))
		}
		//: Match on basename so nested layouts (e.g. ./tool) still resolve.
		if hdr.Typeflag != tar.TypeReg || filepath.Base(hdr.Name) != want {
			continue
		}
		//: gzip.Reader holds the inflate state; close it after the tar reader is drained.
		return tarReader, func() { closeBestEffort(gz, "gzip reader") }, nil
	}
}

// openFromZip buffers the response body (zip requires ReaderAt) and returns
// a reader over the first file whose basename matches want. Closes the inner
// file reader via the cleanup callback.
func openFromZip(body io.Reader, want string) (binary io.Reader, cleanup func(), openErr error) {
	//: zip.NewReader needs ReaderAt + size; HTTP response is a stream, so buffer.
	buf, err := io.ReadAll(body)
	//: Stream read failure — propagate verbatim.
	if err != nil {
		//: No-op cleanup keeps the caller's defer safe.
		return nil, func() {}, classify(ArchiveUnreadable, err,
			errs.String("stage", "buffer_zip"),
			errs.String("format", "zip"))
	}
	zr, err := zip.NewReader(bytes.NewReader(buf), int64(len(buf)))
	//: Malformed zip — abort.
	if err != nil {
		//: No-op cleanup keeps the caller's defer safe.
		return nil, func() {}, classify(ArchiveUnreadable, err,
			errs.String("stage", "open_zip"),
			errs.String("format", "zip"))
	}
	//: Walk every entry until we find one whose basename matches `want`.
	for _, f := range zr.File {
		//: Skip entries whose basename doesn't match — covers nested layouts.
		if filepath.Base(f.Name) != want {
			continue
		}
		//: And skip anything that is not a REGULAR file. A directory or a
		//: symlink can carry the same basename and appear first, and the
		//: replacement path would then install an empty payload or the link's
		//: target bytes as the executable. The archive is authenticated by
		//: then, so this is not an attack — it is a packaging mistake that
		//: would produce an unrunnable binary with no error anywhere.
		if !f.FileInfo().Mode().IsRegular() {
			continue
		}
		rc, err := f.Open()
		//: Opening the entry can fail on corrupt central directory.
		if err != nil {
			//: Carry the entry name so the operator can identify the bad file.
			return nil, func() {}, classify(ArchiveUnreadable, err,
				errs.String("stage", "open_zip_entry"),
				errs.String("format", "zip"),
				errs.String("entry", f.Name))
		}
		//: Cleanup closes the entry reader; ignore the close error (best-effort
		//: since we've already pumped its bytes to the binary temp file).
		return rc, func() { closeBestEffort(rc, "zip entry") }, nil
	}
	//: Walked the whole archive — no matching entry, raise the sentinel.
	return nil, func() {}, refuse(coreupd.BinaryNotInArchive,
		errs.String("want", want),
		errs.String("format", "zip"))
}

// closeBestEffort releases an io.Closer without failing the caller, logging
// the error with the supplied context label so an operator can correlate it
// with the failed cleanup site (zip entry, gzip reader, etc.).
func closeBestEffort(c io.Closer, what string) {
	//: Best-effort Close: log and continue on failure.
	if cerr := c.Close(); cerr != nil {
		log.Printf("close %s: %v", what, cerr)
	}
}

// downloadBinary downloads the binary from GitHub.
func (u *Service) downloadBinary(version string) (resp *http.Response, downloadErr error) {
	// Get platform-specific binary name
	binaryName := u.getBinaryName()
	// Build download URL
	url := fmt.Sprintf(downloadURL, u.src.Owner, u.repoForTag(version), version, binaryName)

	// Make HTTP request to download binary
	resp, err := u.client.Get(url)
	//: Propagate network errors to caller.
	if err != nil {
		//: Same sentinel the non-200 branch below raises — a transport
		//: failure is a download that did not complete just as much as a 503.
		return nil, classify(coreupd.DownloadFailed, err,
			errs.String("stage", "get"),
			errs.String("asset", binaryName))
	}

	//: Fail fast on HTTP errors before streaming.
	if resp.StatusCode != http.StatusOK {
		//: Clean up response to prevent resource leak.
		if cerr := resp.Body.Close(); cerr != nil {
			log.Printf("close response body: %v", cerr)
		}
		//: Return error indicating download failure.
		return nil, refuse(coreupd.DownloadFailed,
			errs.String("stage", "get"),
			errs.String("asset", binaryName),
			errs.Int("status", resp.StatusCode))
	}

	//: Return response to caller for streaming.
	return resp, nil
}

// resolveExecutablePath gets the current executable path with symlinks resolved.
func (u *Service) resolveExecutablePath() (execPath string, resolveErr error) {
	// Get path to current executable
	execPath, err := u.fs.Executable()
	//: Propagate errors in path retrieval.
	if err != nil {
		//: Wrap error to indicate operation.
		return "", classify(ExecutablePathUnresolved, err, errs.String("step", "executable"))
	}

	// Resolve any symlinks in path
	resolved, err := u.fs.EvalSymlinks(execPath)
	//: Propagate errors in symlink resolution.
	if err != nil {
		//: Wrap error to indicate operation. The unresolved path is a field:
		//: it is the one thing that makes the failure actionable, and the one
		//: thing that has no business in a message shown to a user. It is read
		//: from a SEPARATE variable on purpose — assigning EvalSymlinks back
		//: over execPath would have the field record the "" it returns on
		//: failure, which is the path nobody asked about.
		return "", classify(ExecutablePathUnresolved, err,
			errs.String("step", "eval_symlinks"),
			errs.String("path", execPath))
	}

	//: Return the real executable path for replacement.
	return resolved, nil
}

// writeAndReplaceBinary writes content to temp file and replaces executable.
func (u *Service) writeAndReplaceBinary(content io.Reader, execPath string, ready func() error) (err error) {
	// Stage the download next to the target so the common case (a
	// user-writable install dir) gets a same-filesystem, atomic rename with
	// no elevation involved.
	tmpFile, err := u.fs.CreateTemp(filepath.Dir(execPath), u.src.Product+"-update-*")
	//: A directory the current user can't write into at all — most often a
	//: root-owned /usr/local/bin install — leaves nowhere local to stage the
	//: file. Fall back to the OS temp dir; finalizeReplacement's sudo -n
	//: retry performs the actual install move. Windows has no sudo, so there a
	//: directory that refuses the file refuses the update.
	if errors.Is(err, os.ErrPermission) && u.goos != windowsGOOS {
		tmpFile, err = u.fs.CreateTemp("", u.src.Product+"-update-*")
	}
	//: Propagate file creation errors.
	if err != nil {
		//: Wrap error to indicate operation.
		return classify(StagingFailed, err,
			errs.String("step", "create_temp"),
			errs.String("dir", filepath.Dir(execPath)))
	}
	tmpPath := tmpFile.Name()
	closed := false
	//: Safety net for the early returns below. The SUCCESS path closes
	//: explicitly before the rename — see why immediately after the write.
	defer func() {
		//: An already-closed file must not be closed twice.
		if closed {
			return
		}
		err = errors.Join(err, tmpFile.Close())
	}()

	// Write content to temp file
	err = u.writeTempFileContent(tmpFile, content)
	//: Clean up temp file if write fails.
	if err != nil {
		u.fs.Remove(tmpPath)
		//: Return write error.
		return err
	}

	// Close BEFORE the rename, and treat a close failure as a write failure.
	//
	// Deferring the close past finalizeReplacement meant the rename happened
	// while buffered bytes might still be unwritten, and a close-time error —
	// a delayed I/O fault, a quota, a full device — arrived AFTER the old
	// executable had already been replaced. The caller then saw a failure with
	// a possibly truncated binary in place and no way back.
	closed = true
	//: A close that fails means the staged bytes are not all on disk.
	if closeErr := tmpFile.Close(); closeErr != nil {
		u.fs.Remove(tmpPath)
		//: Report it as what it is: the write did not complete.
		return classify(StagingFailed, closeErr, errs.String("step", "close_temp"))
	}

	//: Proceed with atomic replacement of executable.
	return u.finalizeReplacement(tmpPath, execPath, ready)
}

// writeTempFileContent writes content to a file writer.
func (u *Service) writeTempFileContent(writer io.Writer, content io.Reader) error {
	// Copy downloaded content to temp file
	_, err := u.copier.Copy(writer, content)
	//: Propagate stream copy errors.
	if err != nil {
		//: Wrap error to indicate operation.
		return classify(StagingFailed, err, errs.String("step", "write_temp"))
	}

	//: Return success indicator.
	return nil
}

// finalizeReplacement sets permissions and replaces the binary.
func (u *Service) finalizeReplacement(tmpPath, execPath string, ready func() error) error {
	// Set executable permissions on temp file
	err := u.fs.Chmod(tmpPath, executablePerm)
	//: Propagate chmod errors and clean up on failure.
	if err != nil {
		u.fs.Remove(tmpPath)
		//: Wrap error to indicate operation. Still STAGING: the rename has
		//: not run, so the installed binary is exactly as it was.
		return classify(StagingFailed, err, errs.String("step", "chmod_temp"))
	}

	//: The caller's last step, before anything installed changes, an earlier
	//: <binary>.prev included.
	if err := runReady(ready); err != nil {
		u.fs.Remove(tmpPath)
		//: The caller's own error, as it is.
		return err
	}

	//: Keep the previous binary as <binary>.prev when a probe will judge the
	//: new one (probe.go, ADR 0150).
	kept := u.keepPrevious(execPath)

	// Replace the old binary with the new one; from here on, whatever the
	// outcome, what earlier replacements had to leave can go.
	defer u.sweepAside(execPath)
	aside, err := u.replaceFile(tmpPath, execPath)
	//: A clean rename is the common case — nothing left to elevate; the probe,
	//: when the product declared one, decides whether the new binary stands.
	if err == nil {
		//: Success, or the probe's verdict and the rollback.
		return u.probeReplacement(execPath, kept)
	}
	//: Anything other than a permission failure (missing path, cross-device
	//: link, disk full, ...) won't be fixed by retrying as another user, and
	//: Windows has no sudo to retry with.
	if !errors.Is(err, os.ErrPermission) || u.goos == windowsGOOS {
		u.fs.Remove(tmpPath)
		//: Wrap error to indicate operation.
		return classify(ReplacementFailed, err, withAside(aside,
			errs.String("step", "rename"),
			errs.Bool("elevated", false))...)
	}
	//: The install directory needs elevated rights — retry once via
	//: non-interactive sudo (see Service.elevate) before giving up, so an
	//: upgrade run by the owning user doesn't have to be re-invoked by hand.
	if elevateErr := u.elevate(tmpPath, execPath); elevateErr != nil {
		u.fs.Remove(tmpPath)
		//: Name both failures: the original refusal and why the escalated
		//: retry didn't save it. errors.Join, not a discard of either: the
		//: caller branches on coreupd.ElevationNotAuthorised to print the one
		//: opt-in that would unblock the install, and dropping the second
		//: error would make that sentinel invisible to errors.Is while
		//: dropping the first would lose os.ErrPermission. Join keeps both,
		//: and errs.Wrap walks Unwrap() []error to find the typed one — so
		//: origin-wins names the escalation refusal rather than the rename.
		return classify(ReplacementFailed, errors.Join(err, elevateErr),
			errs.String("step", "rename"),
			errs.Bool("elevated", true))
	}

	//: Return success indicator.
	return u.probeReplacement(execPath, kept)
}

// getBinaryName returns the release asset name for the platform captured
// at construction time. Releases use goreleaser-style packaging:
// `<product>_<goos>_<goarch>.tar.gz` on linux/darwin and `.zip` on
// windows. The same archive name is consumed by the devcontainer feature
// install.sh so the project ships a single asset shape (snake_case +
// archive) across all consumers.
func (u *Service) getBinaryName() string {
	//: Snake-case + per-suffix matches the goreleaser convention end-to-end.
	return fmt.Sprintf("%s_%s_%s.%s", u.src.Product, u.goos, u.goarch, u.getArchiveSuffix())
}

// getArchiveSuffix returns the archive format for the platform captured at
// construction. Stored as a separate accessor so openInnerBinary can
// pick the right reader (tar/gzip vs zip) from a single source of truth.
func (u *Service) getArchiveSuffix() string {
	//: Windows ships .zip; Linux/Darwin ship .tar.gz — goreleaser default.
	if u.goos == "windows" {
		//: Windows-only branch: zip is the native archive format on that OS.
		return "zip"
	}
	//: Linux/Darwin default — gzip+tar (goreleaser standard).
	return "tar.gz"
}

// innerBinaryName returns the file name expected INSIDE the release archive.
// goreleaser packs the bare binary at the archive root, so this is just the
// product name (with `.exe` on windows).
func (u *Service) innerBinaryName() string {
	//: Windows binaries carry the `.exe` extension by Go toolchain convention.
	if u.goos == "windows" {
		//: Windows-only branch.
		return u.src.Product + ".exe"
	}
	//: Linux/Darwin — bare executable name.
	return u.src.Product
}
