// Internal tests: what CachedStatus reads, and what it never touches.
package entitlement

import (
	"crypto/ed25519"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
)

// unusedGetter fails the test at its first request.
func unusedGetter(t *testing.T) Getter {
	t.Helper()
	//: CachedStatus must answer without ever reaching for this.
	return stubGet(func(url string) (*http.Response, error) {
		t.Errorf("a request was made to %s, want none", url)
		return nil, errors.New("no network")
	})
}

// treeSnapshot records every entry under root: name, mode, size, modification
// time and content, so a created, touched or rewritten file shows.
func treeSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	seen := map[string]string{}
	walkErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return infoErr
		}
		state := info.Mode().String() + " " + strconv.FormatInt(info.Size(), 10) + " " + info.ModTime().Format(time.RFC3339Nano)
		if info.Mode().IsRegular() {
			raw, readErr := os.ReadFile(path)
			state += " " + string(raw)
			//: A lock file held by somebody else cannot be read on Windows; that
			//: it cannot is the same before and after.
			if readErr != nil {
				state += " unreadable"
			}
		}
		seen[path] = state
		return nil
	})
	if walkErr != nil {
		t.Fatalf("reading %s: %v", root, walkErr)
	}
	return seen
}

// requireSameTree fails when anything under the snapshot's root changed.
func requireSameTree(t *testing.T, before, after map[string]string) {
	t.Helper()
	for path, state := range after {
		if before[path] != state {
			t.Errorf("%s changed or was created", path)
		}
	}
	if len(after) != len(before) {
		t.Errorf("%d entries on disk, want the %d there were", len(after), len(before))
	}
}

// Test_Service_CachedStatus_touchesNothing pins the promise a caller at a
// prompt relies on: no request, no signature, and nothing created or modified,
// whatever state the cache directory is in.
func Test_Service_CachedStatus_touchesNothing(t *testing.T) {
	now := time.Now().Truncate(time.Second)

	tests := []struct {
		name string
		// dir returns the cache directory, empty of any roster.
		dir func(t *testing.T) string
		// seal removes write permission once the roster is planted.
		seal bool
		// inCI offers the process a CI token it must not ask for.
		inCI   bool
		reason string
	}{
		{name: "a writable cache", dir: func(t *testing.T) string { t.Helper(); return t.TempDir() }, reason: "the ordinary case leaves no lock file behind"},
		{name: "a read-only cache", dir: func(t *testing.T) string { t.Helper(); return t.TempDir() }, seal: true, reason: "a read needs no permission to write"},
		{name: "a guard held elsewhere", dir: heldCacheDir, reason: "another process refreshing the cache does not make a reader wait"},
		{name: "a runner offered a CI token", dir: func(t *testing.T) string { t.Helper(); return t.TempDir() }, inCI: true, reason: "a CI seat needs the network, so it is never tried"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url, bearer := "", ""
			if tt.inCI {
				url, bearer = "https://pipelines.actions.githubusercontent.com/token", "runner-secret"
			}
			t.Setenv(actionsTokenURLEnv, url)
			t.Setenv(actionsTokenBearerEnv, bearer)

			vendorPub, vendorPriv, keyErr := ed25519.GenerateKey(nil)
			if keyErr != nil {
				t.Fatalf("generating vendor key: %v", keyErr)
			}
			roster := replaySeatedRoster(now.Add(-time.Minute), map[string]coreent.CIEntitlementValue{"42": {}}, false)
			dir := tt.dir(t)
			if err := writeCachedBundle(dir, signedBundle(t, vendorPriv, roster)); err != nil {
				t.Fatalf("planting the cached bundle: %v", err)
			}
			if tt.seal {
				if err := os.Chmod(dir, 0o500); err != nil {
					t.Fatalf("sealing the cache: %v", err)
				}
				t.Cleanup(func() {
					if err := os.Chmod(dir, cacheDirMode); err != nil {
						t.Errorf("unsealing the cache: %v", err)
					}
				})
			}
			identity := &recordingBoundIdentity{subject: sampleSubject, fingerprint: replayFingerprint}
			svc := NewServiceWithOrigins(unusedGetter(t), identity, vendorPub, verifiedOrigin).WithCache(dir).
				WithBearerFetch(func(string, string) (*http.Response, error) {
					t.Error("a CI token was requested, want no request")
					return nil, errors.New("no network")
				})

			before := treeSnapshot(t, dir)
			status, err := svc.CachedStatus(now)
			requireSameTree(t, before, treeSnapshot(t, dir))
			if err != nil {
				t.Fatalf("CachedStatus() error = %v, want nil (%s)", err, tt.reason)
			}
			if status.Subject != sampleSubject {
				t.Errorf("status.Subject = %q, want %q (%s)", status.Subject, sampleSubject, tt.reason)
			}
			//: Neither proof was asked for: a hardware key would have prompted.
			if calls := identity.unbound + len(identity.boundWith); calls != 0 {
				t.Errorf("the private key was asked for %d proofs, want 0", calls)
			}
			//: Reading a status is not accepting a roster.
			if _, ok := svc.LastVerifiedBundle(); ok {
				t.Error("LastVerifiedBundle() is set by CachedStatus, want it left alone")
			}
		})
	}
}

// Test_Service_CachedStatus_reports pins every field, and that what would make
// Verify ask for more — an update, a proof — is not judged here.
func Test_Service_CachedStatus_reports(t *testing.T) {
	t.Parallel()

	now := time.Now().Truncate(time.Second).UTC()
	issued := now.Add(-time.Hour)
	term := now.Add(30 * 24 * time.Hour)
	entitled := stubIdentity{subject: sampleSubject, fingerprint: replayFingerprint}

	tests := []struct {
		name     string
		identity coreent.Identity
		// term is the subject's own, and floor the roster's version floor.
		term   time.Time
		floor  string
		reason string
	}{
		{name: "a subject with a term", identity: entitled, term: term, reason: "the date a renewal reminder needs"},
		{name: "a subject without a term", identity: entitled, reason: "no term is the zero time, never an invented one"},
		{name: "a build below the floor", identity: entitled, floor: floorVersion, reason: "the floor is reported, not enforced"},
		{
			name:     "a key that is not held",
			identity: stubIdentity{subject: sampleSubject, fingerprint: replayFingerprint, proveErr: coreent.ErrNoPossession},
			reason:   "the roster names this key; holding it is Verify's question",
		},
		{name: "the key the roster still names", identity: rotated(entitled), reason: "a rotation in progress is looked up as Verify looks it up"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			vendorPub, vendorPriv, keyErr := ed25519.GenerateKey(nil)
			if keyErr != nil {
				t.Fatalf("generating vendor key: %v", keyErr)
			}
			roster := replaySeatedRoster(issued, nil, false)
			roster.RequiredVersion = tt.floor
			roster.Subjects = map[string]coreent.SubjectValue{sampleSubject: {Fingerprint: replayFingerprint, ExpiresAt: tt.term}}
			dir := t.TempDir()
			if err := writeCachedBundle(dir, signedBundle(t, vendorPriv, roster)); err != nil {
				t.Fatalf("planting the cached bundle: %v", err)
			}

			status, err := NewServiceWithOrigins(unusedGetter(t), tt.identity, vendorPub, verifiedOrigin).
				WithCache(dir).WithVersion(belowFloorVersion).CachedStatus(now)
			if err != nil {
				t.Fatalf("CachedStatus() error = %v, want nil (%s)", err, tt.reason)
			}
			want := coreent.StatusValue{
				Subject:         sampleSubject,
				ExpiresAt:       tt.term,
				RosterIssuedAt:  issued,
				RosterExpiresAt: roster.ExpiresAt,
				RequiredVersion: tt.floor,
			}
			if status != want {
				t.Errorf("CachedStatus() = %+v, want %+v (%s)", status, want, tt.reason)
			}
		})
	}
}

// Test_Service_CachedStatus_refuses pins one row per named error, a zero status
// with each, and that a refusal writes nothing either.
func Test_Service_CachedStatus_refuses(t *testing.T) {
	t.Parallel()

	now := time.Now().Truncate(time.Second)
	entitled := stubIdentity{subject: sampleSubject, fingerprint: replayFingerprint}
	seated := replaySeatedRoster(now.Add(-time.Minute), nil, false)
	//: genuine plants a well-signed roster.
	genuine := func(roster coreent.RosterValue) func(*testing.T, ed25519.PrivateKey, string) {
		return func(t *testing.T, vendor ed25519.PrivateKey, path string) {
			t.Helper()
			if err := writeCachedBundle(filepath.Dir(path), signedBundle(t, vendor, roster)); err != nil {
				t.Fatalf("planting the cached bundle: %v", err)
			}
		}
	}
	//: bytesAt plants bytes that are not a bundle.
	bytesAt := func(raw string) func(*testing.T, ed25519.PrivateKey, string) {
		return func(t *testing.T, _ ed25519.PrivateKey, path string) {
			t.Helper()
			if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
				t.Fatalf("planting the cached file: %v", err)
			}
		}
	}
	revoked := seated
	revoked.Subjects = map[string]coreent.SubjectValue{}
	lapsed := seated
	lapsed.Subjects = map[string]coreent.SubjectValue{sampleSubject: {Fingerprint: replayFingerprint, ExpiresAt: now.Add(-time.Second)}}

	tests := []struct {
		name     string
		identity stubIdentity
		// noCache leaves the Service without a cache directory, and missing
		// points it at one that does not exist.
		noCache, missing bool
		// plant puts something at the cache file's path, or nothing.
		plant func(t *testing.T, vendor ed25519.PrivateKey, path string)
		// known is an instant this process already authenticated, or zero.
		known   time.Time
		wantErr error
		reason  string
	}{
		{name: "no key", identity: stubIdentity{discoverErr: coreent.ErrNoLicense}, plant: genuine(seated), wantErr: coreent.ErrNoLicense, reason: "there is no subject to look up"},
		{name: "two keys", identity: stubIdentity{discoverErr: coreent.ErrAmbiguousLicense}, plant: genuine(seated), wantErr: coreent.ErrAmbiguousLicense, reason: "which subject to look up is not ours to guess"},
		{name: "no cache directory configured", identity: entitled, noCache: true, wantErr: coreent.ErrRosterNotCached, reason: "nothing is ever kept"},
		{name: "a cache directory that does not exist", identity: entitled, missing: true, wantErr: coreent.ErrRosterNotCached, reason: "a first run, and it is not created here"},
		{name: "an empty cache directory", identity: entitled, wantErr: coreent.ErrRosterNotCached, reason: "never verified online"},
		{
			name: "something that is not a file", identity: entitled,
			plant: func(t *testing.T, _ ed25519.PrivateKey, path string) {
				t.Helper()
				if err := os.Mkdir(path, cacheDirMode); err != nil {
					t.Fatalf("planting a directory: %v", err)
				}
			},
			wantErr: coreent.ErrRosterCacheUnreadable, reason: "present, and not readable as a roster",
		},
		{name: "a file that is not a bundle", identity: entitled, plant: bytesAt("not json"), wantErr: coreent.ErrRosterCacheUnreadable, reason: "damaged is not absent, and not forged"},
		{
			name: "a genuine roster past the size cap", identity: entitled,
			plant: func(t *testing.T, vendor ed25519.PrivateKey, path string) {
				t.Helper()
				if err := os.WriteFile(path, oversizedBundle(t, vendor, now), 0o600); err != nil {
					t.Fatalf("planting the cached file: %v", err)
				}
			},
			wantErr: coreent.ErrRosterCacheUnreadable, reason: "the cap Verify applies applies here",
		},
		{
			name: "a roster signed by somebody else", identity: entitled,
			plant: func(t *testing.T, _ ed25519.PrivateKey, path string) {
				t.Helper()
				_, stranger, keyErr := ed25519.GenerateKey(nil)
				if keyErr != nil {
					t.Fatalf("generating the other key: %v", keyErr)
				}
				genuine(seated)(t, stranger, path)
			},
			wantErr: coreent.ErrRosterUnsigned, reason: "the signature is verified on every read",
		},
		{name: "a roster past its window", identity: entitled, plant: genuine(replaySeatedRoster(now.Add(-11*time.Hour), nil, false)), wantErr: coreent.ErrRosterStale, reason: "an old answer is not reported as current"},
		{name: "a roster signed after the local clock", identity: entitled, plant: genuine(replaySeatedRoster(now.Add(time.Hour), nil, false)), wantErr: coreent.ErrClockRegressed, reason: "every date reported would be compared with a wrong clock"},
		{name: "a clock behind what this process verified", identity: entitled, plant: genuine(seated), known: now.Add(time.Minute), wantErr: coreent.ErrClockRegressed, reason: "the later evidence is this process's own, not the file's"},
		{name: "a subject that is not listed", identity: entitled, plant: genuine(revoked), wantErr: coreent.ErrRevoked, reason: "absent and withdrawn read the same in a roster"},
		{name: "a subject past its term", identity: entitled, plant: genuine(lapsed), wantErr: coreent.ErrLicenseExpired, reason: "the roster is current and the term is not"},
		{name: "another key", identity: stubIdentity{subject: sampleSubject, fingerprint: "SHA256:other"}, plant: genuine(seated), wantErr: coreent.ErrKeyMismatch, reason: "the status would be somebody else's"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			vendorPub, vendorPriv, keyErr := ed25519.GenerateKey(nil)
			if keyErr != nil {
				t.Fatalf("generating vendor key: %v", keyErr)
			}
			root := t.TempDir()
			dir := root
			if tt.missing {
				dir = filepath.Join(root, "product")
			}
			if tt.plant != nil {
				tt.plant(t, vendorPriv, cachedBundlePath(dir))
			}
			if tt.noCache {
				dir = ""
			}
			svc := NewServiceWithOrigins(unusedGetter(t), tt.identity, vendorPub, verifiedOrigin).WithCache(dir)
			if !tt.known.IsZero() {
				svc.raiseMarkFloor(markRecord{issued: tt.known, present: true})
			}

			before := treeSnapshot(t, root)
			status, err := svc.CachedStatus(now)
			requireSameTree(t, before, treeSnapshot(t, root))
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("CachedStatus() error = %v, want %v (%s)", err, tt.wantErr, tt.reason)
			}
			//: "Cannot decide" is Verify's answer about the network, and no
			//: caller should mistake a local file for it.
			if errors.Is(err, coreent.ErrRosterUnreachable) {
				t.Errorf("CachedStatus() error = %v, want nothing about reaching an origin (%s)", err, tt.reason)
			}
			if status != (coreent.StatusValue{}) {
				t.Errorf("CachedStatus() = %+v, want a zero status with an error (%s)", status, tt.reason)
			}
		})
	}
}
