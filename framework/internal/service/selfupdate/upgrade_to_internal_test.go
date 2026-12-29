// White-box tests for UpgradeTo: the stable release a caller names, older
// or not, behind every check Upgrade makes.
package selfupdate

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	coreupd "github.com/kitsunium/sdk/framework/internal/core/selfupdate"
	"github.com/kitsunium/sdk/internal/kernel/errs"
	"github.com/kitsunium/sdk/pkg/v1/clock"
)

// eventLog keeps, in order, the paths a scenario fetched.
type eventLog struct {
	mu     sync.Mutex
	events []string
}

// add appends one event.
func (l *eventLog) add(event string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, event)
}

// all returns the events so far.
func (l *eventLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.events)
}

// releaseMetadata is one answer of the release API, by path.
type releaseMetadata struct {
	path   string
	status int
	body   string
}

// stableTagPath is where a stable release is looked up by its tag.
func stableTagPath(tag string) string {
	return "/repos/" + testSource.Owner + "/" + testSource.StableRepo + "/releases/tags/" + tag
}

// stableRelease is the metadata of a published stable release.
func stableRelease(tag string) releaseMetadata {
	return releaseMetadata{path: stableTagPath(tag), status: http.StatusOK, body: `{"tag_name":"` + tag + `"}`}
}

// serveRelease logs every request and answers the one metadata path, then the
// assets of fixture, and 404 for the rest.
func serveRelease(t *testing.T, log *eventLog, meta releaseMetadata, fixture *releaseFixture) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		log.add("get " + r.URL.Path)
		//: The one release the API knows.
		if r.URL.Path == meta.path {
			w.WriteHeader(meta.status)
			if _, err := w.Write([]byte(meta.body)); err != nil {
				t.Logf("response Write: %v", err)
			}
			return
		}
		if !fixture.serveAsset(t, w, r.URL.Path) {
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

// A named version is installed whether it is older or newer than the running
// one, from the repository of stable releases.
func TestUpgradeToInstallsTheNamedVersionOlderOrNot(t *testing.T) {
	t.Parallel()
	type tc struct {
		name    string
		running string
	}
	tests := []tc{
		{name: "older than the running version", running: "v3.0.0"},
		{name: "newer than the running version", running: "v1.0.0"},
		{name: "on a build with no release version", running: "dev"},
	}

	runCase := func(t *testing.T, c tc) {
		const tag = "v2.0.0"
		exe, _ := installSet(t, false)
		log := &eventLog{}
		fixture := setFixture(t, makeTarGzMembers(t, [2]string{testSource.Product, "named binary"}))
		svc := signedServiceFor(t, fixture.pub, setFS{exe: exe}, serveRelease(t, log, stableRelease(tag), &fixture))
		svc.version = c.running

		info, err := svc.UpgradeTo(tag, nil)
		if err != nil {
			t.Fatalf("UpgradeTo(%s) from %s = %v (%s)", tag, c.running, err, diagnose(err))
		}
		if want := (UpdateValue{Available: true, CurrentVersion: c.running, LatestVersion: tag}); info != want {
			t.Errorf("info = %+v, want %+v", info, want)
		}
		if got := readOr(t, exe); got != "named binary" {
			t.Errorf("binary = %q, want the named version's", got)
		}
		//: Nothing was asked of the candidates' repository.
		for _, event := range log.all() {
			if !strings.Contains(event, "/"+testSource.StableRepo+"/") {
				t.Errorf("%s: not the stable repository", event)
			}
		}
	}

	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}

// Naming the running version is a success that fetches and writes nothing.
func TestUpgradeToOfTheRunningVersionFetchesNothing(t *testing.T) {
	t.Parallel()
	type tc struct {
		name    string
		running string
	}
	tests := []tc{
		{name: "with its v", running: "v2.0.0"},
		{name: "without its v", running: "2.0.0"},
	}

	runCase := func(t *testing.T, c tc) {
		getter := &recordingGetter{}
		svc := NewUpdaterWithDeps(c.running, testSource, getter, untouchedFS(t), &mockCopier{})

		info, err := svc.UpgradeTo("v2.0.0", func() error {
			t.Error("ready was called with nothing to replace")
			return nil
		})
		if err != nil {
			t.Fatalf("UpgradeTo of the running version = %v", err)
		}
		if want := (UpdateValue{CurrentVersion: c.running, LatestVersion: "v2.0.0"}); info != want {
			t.Errorf("info = %+v, want %+v", info, want)
		}
		if fetched := getter.urls(); len(fetched) != 0 {
			t.Errorf("fetched %v, want nothing", fetched)
		}
	}

	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}

// A tag that names no published stable release is refused before any asset is
// fetched, each with its own sentinel; one whose form says so already is
// refused before the host is asked anything.
func TestUpgradeToRefusesWhatIsNotAPublishedStableRelease(t *testing.T) {
	t.Parallel()
	type tc struct {
		name      string
		tag       string
		status    int
		body      string
		wantErrIs error
		wantAsked int
	}
	tests := []tc{
		{name: "an empty tag", wantErrIs: ReleaseTagRequired},
		{name: "a word", tag: "latest", wantErrIs: coreupd.InvalidTag},
		{name: "a version without its v", tag: "2.0.0", wantErrIs: coreupd.InvalidTag},
		{name: "an incomplete version", tag: "v2.0", wantErrIs: coreupd.InvalidTag},
		{name: "a tag that would leave its URL segment", tag: "v2.0.0/../v1.0.0", wantErrIs: coreupd.InvalidTag},
		{name: "a prerelease no version admits", tag: "v2.0.0-01", wantErrIs: coreupd.InvalidTag},
		{name: "empty build metadata", tag: "v1.45.2+", wantErrIs: coreupd.InvalidTag},
		{name: "build metadata that would leave its URL segment", tag: "v1.45.2+a/b", wantErrIs: coreupd.InvalidTag},
		{name: "build metadata with an empty identifier", tag: "v1.45.2+a..b", wantErrIs: coreupd.InvalidTag},
		{name: "a prerelease carrying build metadata", tag: "v1.45.2-rc.1+b", wantErrIs: coreupd.NotStable},
		{name: "a prerelease by its form", tag: "v2.0.0-rc.1", wantErrIs: coreupd.NotStable},
		{
			name: "an absent release", tag: "v2.0.0", status: http.StatusNotFound, body: `{"message":"Not Found"}`,
			wantErrIs: coreupd.ReleaseNotFound, wantAsked: 1,
		},
		{
			name: "a draft", tag: "v2.0.0", status: http.StatusOK, body: `{"tag_name":"v2.0.0","draft":true}`,
			wantErrIs: coreupd.DraftRelease, wantAsked: 1,
		},
		{
			name: "a prerelease by what the host reports", tag: "v2.0.0", status: http.StatusOK,
			body: `{"tag_name":"v2.0.0","prerelease":true}`, wantErrIs: coreupd.NotStable, wantAsked: 1,
		},
		{
			name: "a host that fails", tag: "v2.0.0", status: http.StatusInternalServerError, body: `error`,
			wantErrIs: coreupd.UnexpectedStatus, wantAsked: 1,
		},
	}

	runCase := func(t *testing.T, c tc) {
		log := &eventLog{}
		fixture := newReleaseFixture(t, []byte("named binary"))
		meta := releaseMetadata{path: stableTagPath(c.tag), status: c.status, body: c.body}
		svc := signedServiceFor(t, fixture.pub, untouchedFS(t), serveRelease(t, log, meta, &fixture))

		info, err := svc.UpgradeTo(c.tag, func() error {
			t.Error("ready was called for a tag that is refused")
			return nil
		})

		if !errors.Is(err, c.wantErrIs) {
			t.Fatalf("UpgradeTo(%q) = %v, want errors.Is %v", c.tag, err, c.wantErrIs)
		}
		if want := (UpdateValue{CurrentVersion: "v1.0.0"}); info != want {
			t.Errorf("info = %+v, want %+v", info, want)
		}
		//: The metadata at most, and no asset.
		if got := log.all(); len(got) != c.wantAsked {
			t.Errorf("events = %v, want %d metadata request(s) alone", got, c.wantAsked)
		}
	}

	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}

// Naming an older version relaxes no check: whatever Upgrade refuses is
// refused here, as is a version the mirror does not hold, and the installed
// binary stays as it was, byte for byte.
func TestUpgradeToRelaxesNoCheckForAnOlderVersion(t *testing.T) {
	t.Parallel()
	const domain = "acme/widget/release/v1"
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	type tc struct {
		name      string
		mutate    func(t *testing.T, f *releaseFixture)
		configure func(svc *Service)
		absent    bool
		wantErrIs error
	}
	tests := []tc{
		{name: "a version the public mirror does not hold", absent: true, wantErrIs: coreupd.ReleaseNotFound},
		{
			name: "a build with no vendor key", configure: func(svc *Service) { svc.WithVendorKey(nil) },
			wantErrIs: coreupd.NoVendorKey,
		},
		{
			name: "a manifest another key signed",
			mutate: func(t *testing.T, f *releaseFixture) {
				t.Helper()
				_, impostor := vendorKeypair(t)
				f.sig = signManifest(impostor, f.manifest)
			},
			wantErrIs: coreupd.SignatureInvalid,
		},
		{
			name: "an archive the signed manifest does not cover",
			mutate: func(t *testing.T, f *releaseFixture) {
				t.Helper()
				f.manifest = []byte(strings.Repeat("a", sha256HexLen) + "  " + hostAssetName() + "\n")
				f.sig = signManifest(f.priv, f.manifest)
			},
			wantErrIs: coreupd.ChecksumMismatch,
		},
		{
			name: "a signed statement past its expiry",
			mutate: func(t *testing.T, f *releaseFixture) {
				t.Helper()
				f.manifest = domainStatement("v2.0.0", "2026-12-01T00:00:00Z", f.manifest)
				f.sig = signDomain(f.priv, domain, f.manifest)
			},
			configure: func(svc *Service) { svc.WithSignatureDomain(domain).withClock(clock.NewManualClock(now)) },
			wantErrIs: coreupd.SignatureInvalid,
		},
	}

	runCase := func(t *testing.T, c tc) {
		const tag = "v2.0.0"
		exe, _ := installSet(t, false)
		log := &eventLog{}
		fixture := setFixture(t, makeTarGzMembers(t, [2]string{testSource.Product, "named binary"}))
		if c.mutate != nil {
			c.mutate(t, &fixture)
		}
		meta := stableRelease(tag)
		//: The mirror answers that it holds no such release.
		if c.absent {
			meta.status = http.StatusNotFound
		}
		svc := signedServiceFor(t, fixture.pub, setFS{exe: exe}, serveRelease(t, log, meta, &fixture))
		svc.version = "v3.0.0"
		if c.configure != nil {
			c.configure(svc)
		}

		_, err := svc.UpgradeTo(tag, func() error {
			t.Error("ready was called for a release a check refuses")
			return nil
		})

		if !errors.Is(err, c.wantErrIs) {
			t.Fatalf("UpgradeTo(%s) = %v, want errors.Is %v", tag, err, c.wantErrIs)
		}
		if got := readOr(t, exe); got != "old binary" {
			t.Errorf("binary = %q, want it untouched", got)
		}
		if got := dirEntries(t, filepath.Dir(exe)); !slices.Equal(got, []string{testSource.Product}) {
			t.Errorf("directory = %v, want the binary alone", got)
		}
	}

	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}

// A version published before releases were signed can be named, stable or
// candidate: it is refused, and nothing is installed.
func TestANamedVersionWithoutASignatureInstallsNothing(t *testing.T) {
	t.Parallel()
	type tc struct {
		name    string
		tag     string
		meta    releaseMetadata
		install func(svc *Service, tag string) error
	}
	tests := []tc{
		{
			name: "a stable release named to UpgradeTo", tag: "v2.0.0", meta: stableRelease("v2.0.0"),
			install: func(svc *Service, tag string) error {
				_, err := svc.UpgradeTo(tag, func() error { return errors.New("ready was called") })
				return err
			},
		},
		{
			name: "a candidate named to DownloadCandidate", tag: "v2.0.0-rc.1",
			meta: releaseMetadata{
				path:   "/repos/" + testSource.Owner + "/" + testSource.DevRepo + "/releases/tags/v2.0.0-rc.1",
				status: http.StatusOK, body: `{"tag_name":"v2.0.0-rc.1","prerelease":true}`,
			},
			install: func(svc *Service, tag string) error {
				_, err := svc.DownloadCandidate(tag)
				return err
			},
		},
	}

	runCase := func(t *testing.T, c tc) {
		exe, _ := installSet(t, false)
		fixture := setFixture(t, makeTarGzMembers(t, [2]string{testSource.Product, "unsigned binary"}))
		published := serveRelease(t, &eventLog{}, c.meta, &fixture)
		//: Everything the release holds but its signature.
		unsigned := func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/"+signatureAssetName) {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			published(w, r)
		}
		svc := signedServiceFor(t, fixture.pub, setFS{exe: exe}, unsigned)

		if err := c.install(svc, c.tag); !errors.Is(err, coreupd.SignatureMissing) {
			t.Fatalf("installing %s = %v, want errors.Is SignatureMissing", c.tag, err)
		}
		if got := readOr(t, exe); got != "old binary" {
			t.Errorf("binary = %q, want it untouched", got)
		}
		if got := dirEntries(t, filepath.Dir(exe)); !slices.Equal(got, []string{testSource.Product}) {
			t.Errorf("directory = %v, want the binary alone", got)
		}
	}

	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}

// An older version whose binary does not answer its probe gives way to the
// one that was running.
func TestUpgradeToPutsTheRunningBinaryBackWhenTheProbeFails(t *testing.T) {
	t.Parallel()
	const tag = "v2.0.0"
	exe, _ := installSet(t, false)
	fixture := setFixture(t, makeTarGzMembers(t, [2]string{testSource.Product, "named binary"}))
	svc := signedServiceFor(t, fixture.pub, setFS{exe: exe}, serveRelease(t, &eventLog{}, stableRelease(tag), &fixture)).
		WithProbe([]string{"version"}, time.Second)
	svc.version = "v3.0.0"
	svc.probe.run = func(context.Context, string, []string) error {
		return errs.NewRuntime(0x00_03_42_FF, "PROBE_TEST", "the named binary crashed", "test")
	}

	info, err := svc.UpgradeTo(tag, nil)

	if !errs.HasCode(err, CodeProbeFailed) || !strings.Contains(fieldsOf(err), "rolled_back=true") {
		t.Fatalf("UpgradeTo = %v (%s), want PROBE_FAILED rolled back", err, fieldsOf(err))
	}
	if info.Available {
		t.Errorf("info = %+v, want no version reported installed", info)
	}
	if got := readOr(t, exe); got != "old binary" {
		t.Errorf("binary = %q, want the previous one back", got)
	}
}

// ready is called once, every new file staged, while what is installed is still
// the old version, for a lone binary as for a set.
func TestUpgradeToCallsReadyBeforeAnythingInstalledChanges(t *testing.T) {
	t.Parallel()
	const tag = "v2.0.0"
	type tc struct {
		name          string
		withCompanion bool
	}
	tests := []tc{
		{name: "a lone binary"},
		{name: "a set", withCompanion: true},
	}

	runCase := func(t *testing.T, c tc) {
		exe, companion := installSet(t, c.withCompanion)
		fixture := setFixture(t, makeTarGzMembers(t,
			[2]string{testSource.Product, "named binary"}, [2]string{companionName, "named companion"}))
		svc := signedServiceFor(t, fixture.pub, setFS{exe: exe}, serveRelease(t, &eventLog{}, stableRelease(tag), &fixture)).
			WithCompanions(companionName)
		calls := 0

		_, err := svc.UpgradeTo(tag, func() error {
			calls++
			if got := readOr(t, exe); got != "old binary" {
				t.Errorf("binary at the call = %q, want the old one", got)
			}
			if got := readOr(t, companion); c.withCompanion && got != "old companion" {
				t.Errorf("companion at the call = %q, want the old one", got)
			}
			staged := func(entry string) bool { return strings.Contains(entry, "-update-") }
			if got := dirEntries(t, filepath.Dir(exe)); !slices.ContainsFunc(got, staged) {
				t.Errorf("directory at the call = %v, want the new files staged", got)
			}
			return nil
		})
		if err != nil || calls != 1 {
			t.Fatalf("UpgradeTo = %v with %d call(s) of ready, want success and one", err, calls)
		}
		if got := readOr(t, exe); got != "named binary" {
			t.Errorf("binary = %q, want the named version's", got)
		}
		if got := readOr(t, companion); c.withCompanion && got != "named companion" {
			t.Errorf("companion = %q, want the named version's", got)
		}
	}

	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}

// An error of ready replaces nothing, leaves nothing staged, keeps an earlier
// <binary>.prev and comes back as the very value ready returned.
func TestUpgradeToReturnsTheErrorOfReadyAsItIs(t *testing.T) {
	t.Parallel()
	const tag = "v2.0.0"
	plain := errors.New("the settings file is locked")
	typed := errs.NewRuntime(0x00_03_42_FF, "READY_TEST", "the settings file is locked", "test")
	type tc struct {
		name          string
		cause         error
		withCompanion bool
	}
	tests := []tc{
		{name: "a lone binary", cause: plain},
		{name: "a set", cause: plain, withCompanion: true},
		{name: "a lone binary, a typed error", cause: typed},
		{name: "a set, a typed error", cause: typed, withCompanion: true},
	}

	runCase := func(t *testing.T, c tc) {
		exe, companion := installSet(t, c.withCompanion)
		if err := os.WriteFile(exe+prevSuffix, []byte("earlier binary"), 0o755); err != nil {
			t.Fatal(err)
		}
		before := dirEntries(t, filepath.Dir(exe))
		fixture := setFixture(t, makeTarGzMembers(t,
			[2]string{testSource.Product, "named binary"}, [2]string{companionName, "named companion"}))
		svc := signedServiceFor(t, fixture.pub, setFS{exe: exe}, serveRelease(t, &eventLog{}, stableRelease(tag), &fixture)).
			WithCompanions(companionName).
			WithProbe([]string{"version"}, time.Second)

		info, err := svc.UpgradeTo(tag, func() error { return c.cause })

		//: The very value is what the method promises.
		if err != c.cause {
			t.Fatalf("UpgradeTo = %#v, want the error ready returned", err)
		}
		if info.Available {
			t.Errorf("info = %+v, want no version reported installed", info)
		}
		if got := readOr(t, exe); got != "old binary" {
			t.Errorf("binary = %q, want it untouched", got)
		}
		if got := readOr(t, companion); c.withCompanion && got != "old companion" {
			t.Errorf("companion = %q, want it untouched", got)
		}
		if got := readOr(t, exe+prevSuffix); got != "earlier binary" {
			t.Errorf("%s = %q, want the one kept earlier", prevSuffix, got)
		}
		if got := dirEntries(t, filepath.Dir(exe)); !slices.Equal(got, before) {
			t.Errorf("directory = %v, want %v", got, before)
		}
	}

	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}

// A stable tag with build metadata is installed, under that very tag in every
// URL built.
func TestUpgradeToInstallsATagWithBuildMetadata(t *testing.T) {
	t.Parallel()
	const tag = "v1.45.2+mirror-build.1"
	exe, _ := installSet(t, false)
	log := &eventLog{}
	fixture := setFixture(t, makeTarGzMembers(t, [2]string{testSource.Product, "named binary"}))
	svc := signedServiceFor(t, fixture.pub, setFS{exe: exe}, serveRelease(t, log, stableRelease(tag), &fixture))

	if _, err := svc.UpgradeTo(tag, nil); err != nil {
		t.Fatalf("UpgradeTo(%s) = %v (%s)", tag, err, diagnose(err))
	}
	if got := readOr(t, exe); got != "named binary" {
		t.Errorf("binary = %q, want the named version's", got)
	}
	assets := "get /" + testSource.Owner + "/" + testSource.StableRepo + "/releases/download/" + tag + "/"
	want := []string{"get " + stableTagPath(tag), assets + hostAssetName(), assets + checksumsAssetName, assets + signatureAssetName}
	got := log.all()
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("requests = %v, want %v", got, want)
	}
}

// DownloadCandidate reads tags by the same pattern: a candidate that carries
// build metadata is installed from the candidates' repository.
func TestDownloadCandidateAcceptsBuildMetadata(t *testing.T) {
	t.Parallel()
	const tag = "v2.0.0-rc.1+build.5"
	exe, _ := installSet(t, false)
	log := &eventLog{}
	fixture := setFixture(t, makeTarGzMembers(t, [2]string{testSource.Product, "candidate binary"}))
	meta := releaseMetadata{
		path:   "/repos/" + testSource.Owner + "/" + testSource.DevRepo + "/releases/tags/" + tag,
		status: http.StatusOK, body: `{"tag_name":"` + tag + `","prerelease":true}`,
	}
	svc := signedServiceFor(t, fixture.pub, setFS{exe: exe}, serveRelease(t, log, meta, &fixture))

	info, err := svc.DownloadCandidate(tag)
	if err != nil || !info.Available {
		t.Fatalf("DownloadCandidate(%s) = %+v, %v (%s)", tag, info, err, diagnose(err))
	}
	if got := readOr(t, exe); got != "candidate binary" {
		t.Errorf("binary = %q, want the candidate's", got)
	}
}

// Upgrade keeps its own rule: a latest release that is older is not installed.
func TestUpgradeStillInstallsNothingOlder(t *testing.T) {
	t.Parallel()
	exe, _ := installSet(t, false)
	log := &eventLog{}
	fixture := setFixture(t, makeTarGzMembers(t, [2]string{testSource.Product, "older binary"}))
	latest := releaseMetadata{
		path:   "/repos/" + testSource.Owner + "/" + testSource.StableRepo + "/releases/latest",
		status: http.StatusOK, body: `{"tag_name":"v0.9.0"}`,
	}
	svc := signedServiceFor(t, fixture.pub, setFS{exe: exe}, serveRelease(t, log, latest, &fixture))

	info, err := svc.Upgrade()

	if err != nil || info.Available {
		t.Fatalf("Upgrade() = %+v, %v, want nothing to install", info, err)
	}
	if got := readOr(t, exe); got != "old binary" {
		t.Errorf("binary = %q, want it untouched", got)
	}
	if got := log.all(); len(got) != 1 {
		t.Errorf("events = %v, want the version check alone", got)
	}
}
