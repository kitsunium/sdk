// Internal tests: what LastVerifiedBundle hands out, and what never reaches it.
package entitlement

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
	"github.com/kitsunium/sdk/pkg/v1/lock"
	"github.com/kitsunium/sdk/pkg/v1/proc"
)

// verifiedOrigin is the one publication point these tests read from. Its host is
// never contacted: the getter answers for it.
var verifiedOrigin = []coreent.OriginValue{{Name: "primary", BundleURL: "https://primary.invalid/roster.signed.json"}}

// blockedCacheDir returns a cache directory that cannot be created, because its
// parent is a regular file. It refuses a privileged user too, which a mode bit
// would not.
func blockedCacheDir(t *testing.T) string {
	t.Helper()
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("writing the blocker: %v", err)
	}
	//: A directory under a file is one no MkdirAll can make.
	return filepath.Join(blocker, "cache")
}

// heldCacheDir returns a cache directory whose guard another holder keeps for
// the whole test, which is what another process refreshing it looks like.
func heldCacheDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	holder, lockErr := lock.NewFileLocker(lock.FileConfig{Dir: dir, Poll: cacheLockPoll})
	//: Where there is no file lock there is no stand-down to reproduce.
	if errors.Is(lockErr, proc.UnsupportedPlatform) {
		t.Skipf("no file lock on %s, so no other holder can keep the cache", runtime.GOOS)
	}
	if lockErr != nil {
		t.Fatalf("building the holder's locker: %v", lockErr)
	}
	lease, acquireErr := holder.Acquire(t.Context(), cacheLockName)
	if acquireErr != nil {
		t.Fatalf("holding the cache guard: %v", acquireErr)
	}
	//: The test's own context is cancelled before a cleanup runs.
	ctx := context.WithoutCancel(t.Context())
	t.Cleanup(func() {
		if err := lease.Release(ctx); err != nil {
			t.Errorf("releasing the cache guard: %v", err)
		}
	})
	return dir
}

// Test_Service_LastVerifiedBundle_survivesACacheItCannotWrite pins the reason
// the accessor exists: a verification that succeeded and could not be cached
// still leaves its bytes reachable, and nothing is reachable before it.
func Test_Service_LastVerifiedBundle_survivesACacheItCannotWrite(t *testing.T) {
	//: A runner that can mint a token would send Verify down the CI path.
	t.Setenv(actionsTokenURLEnv, "")
	t.Setenv(actionsTokenBearerEnv, "")

	tests := []struct {
		name string
		// dir returns the cache directory the Service is pointed at.
		dir func(t *testing.T) string
		// wantCached is whether the cache file must exist afterwards.
		wantCached bool
		reason     string
	}{
		{name: "a writable cache", dir: func(t *testing.T) string { t.Helper(); return t.TempDir() }, wantCached: true, reason: "the accessor does not depend on the cache failing"},
		{name: "a directory that cannot be created", dir: blockedCacheDir, reason: "the cache is the only other copy, and it was never written"},
		{name: "a guard held elsewhere", dir: heldCacheDir, reason: "an install that stood down did not un-authenticate the bytes"},
		{name: "no cache at all", dir: func(*testing.T) string { return "" }, reason: "a Service with no cache still authenticated a roster"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vendorPub, vendorPriv, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatalf("generating vendor key: %v", err)
			}
			now := time.Now().Truncate(time.Second)
			dir := tt.dir(t)
			served := signedBundle(t, vendorPriv, replaySeatedRoster(now, nil, false))
			svc := NewServiceWithOrigins(&stubRoundTripper{bundle: served},
				stubIdentity{subject: sampleSubject, fingerprint: replayFingerprint},
				vendorPub, verifiedOrigin).WithCache(dir)

			//: Nothing has been authenticated yet, and the accessor says so.
			if raw, ok := svc.LastVerifiedBundle(); ok || raw != nil {
				t.Fatalf("LastVerifiedBundle() before any Verify = (%d bytes, %t), want (nil, false)", len(raw), ok)
			}
			if _, verifyErr := svc.Verify(now); verifyErr != nil {
				t.Fatalf("Verify() error = %v, want nil (%s)", verifyErr, tt.reason)
			}
			//: The premise: without it a row could pass on a cache that was
			//: written after all.
			if dir != "" {
				_, statErr := os.Stat(cachedBundlePath(dir))
				if cached := statErr == nil; cached != tt.wantCached {
					t.Fatalf("the cache file exists = %t, want %t — the row's premise does not hold", cached, tt.wantCached)
				}
			}

			raw, ok := svc.LastVerifiedBundle()
			if !ok || !bytes.Equal(raw, served) {
				t.Fatalf("LastVerifiedBundle() = (%d bytes, %t), want the %d bytes served, verbatim (%s)", len(raw), ok, len(served), tt.reason)
			}
			//: What a process handed these bytes does with them.
			if _, parseErr := ParseBundle(raw, vendorPub, now); parseErr != nil {
				t.Errorf("ParseBundle(LastVerifiedBundle()) error = %v, want nil", parseErr)
			}
		})
	}
}

// Test_Service_LastVerifiedBundle_ignoresARefusedDocument pins that bytes merely
// received never reach the accessor, whether or not a good roster came first.
func Test_Service_LastVerifiedBundle_ignoresARefusedDocument(t *testing.T) {
	t.Parallel()

	now := time.Now().Truncate(time.Second)

	tests := []struct {
		name string
		// offer builds the document served after the good one. stranger signs
		// with a key the Service does not accept.
		offer   func(t *testing.T, vendor, stranger ed25519.PrivateKey) []byte
		wantErr error
		// needsPrior marks a document refused only because of the good one
		// before it; alone, it is an ordinary roster.
		needsPrior bool
	}{
		{
			name: "signed by somebody else",
			offer: func(t *testing.T, _, stranger ed25519.PrivateKey) []byte {
				t.Helper()
				return signedBundle(t, stranger, replaySeatedRoster(now, nil, false))
			},
			wantErr: coreent.ErrRosterUnsigned,
		},
		{
			name: "past its window",
			offer: func(t *testing.T, vendor, _ ed25519.PrivateKey) []byte {
				t.Helper()
				return signedBundle(t, vendor, replaySeatedRoster(now.Add(-11*time.Hour), nil, false))
			},
			wantErr: coreent.ErrRosterStale,
		},
		{
			name: "older than the one already accepted",
			offer: func(t *testing.T, vendor, _ ed25519.PrivateKey) []byte {
				t.Helper()
				return signedBundle(t, vendor, replaySeatedRoster(now.Add(-2*time.Hour), nil, false))
			},
			wantErr:    coreent.ErrRosterStale,
			needsPrior: true,
		},
		{
			name: "another statement signed at the same instant",
			offer: func(t *testing.T, vendor, _ ed25519.PrivateKey) []byte {
				t.Helper()
				return signedBundle(t, vendor, replaySeatedRoster(now.Add(-time.Hour), nil, true))
			},
			wantErr:    coreent.ErrRosterStale,
			needsPrior: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			vendorPub, vendorPriv, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatalf("generating vendor key: %v", err)
			}
			_, strangerPriv, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatalf("generating the stranger's key: %v", err)
			}
			offered := tt.offer(t, vendorPriv, strangerPriv)

			//: rosterFrom rather than currentRoster: the refusal under test is
			//: the origin's, and the offline fallback would answer after it.
			if !tt.needsPrior {
				fresh := NewServiceWithOrigins(&stubRoundTripper{bundle: offered}, stubIdentity{}, vendorPub, verifiedOrigin).WithCache(t.TempDir())
				if _, offerErr := fresh.rosterFrom(verifiedOrigin[0], now); !errors.Is(offerErr, tt.wantErr) {
					t.Fatalf("rosterFrom() alone error = %v, want %v", offerErr, tt.wantErr)
				}
				if raw, ok := fresh.LastVerifiedBundle(); ok || raw != nil {
					t.Errorf("LastVerifiedBundle() after a refusal alone = (%d bytes, %t), want (nil, false)", len(raw), ok)
				}
			}

			good := signedBundle(t, vendorPriv, replaySeatedRoster(now.Add(-time.Hour), nil, false))
			getter := &stubRoundTripper{bundle: good}
			svc := NewServiceWithOrigins(getter, stubIdentity{}, vendorPub, verifiedOrigin).WithCache(t.TempDir())
			if _, goodErr := svc.rosterFrom(verifiedOrigin[0], now); goodErr != nil {
				t.Fatalf("rosterFrom(good) error = %v, want nil", goodErr)
			}
			getter.bundle = offered
			if _, offerErr := svc.rosterFrom(verifiedOrigin[0], now); !errors.Is(offerErr, tt.wantErr) {
				t.Fatalf("rosterFrom() error = %v, want %v", offerErr, tt.wantErr)
			}
			if raw, ok := svc.LastVerifiedBundle(); !ok || !bytes.Equal(raw, good) {
				t.Errorf("LastVerifiedBundle() = (%d bytes, %t), want the good roster still", len(raw), ok)
			}
		})
	}
}

// Test_Service_LastVerifiedBundle_answersFromTheCacheOffline pins that the
// offline fallback fills the accessor with the bytes it read back and
// authenticated, and that a cached copy it refuses does not.
func Test_Service_LastVerifiedBundle_answersFromTheCacheOffline(t *testing.T) {
	t.Parallel()

	now := time.Now().Truncate(time.Second)

	tests := []struct {
		name string
		// issued is when the cached roster was signed; its window is ten hours.
		issued time.Time
		// forged signs the cached copy with a key the Service does not accept.
		forged bool
		wantOK bool
	}{
		{name: "a genuine copy in its window", issued: now.Add(-time.Hour), wantOK: true},
		{name: "a forged copy", issued: now.Add(-time.Hour), forged: true},
		{name: "a copy past its window", issued: now.Add(-11 * time.Hour)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			vendorPub, signer, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatalf("generating vendor key: %v", err)
			}
			if tt.forged {
				if _, signer, err = ed25519.GenerateKey(nil); err != nil {
					t.Fatalf("generating the forger's key: %v", err)
				}
			}
			dir := t.TempDir()
			cached := signedBundle(t, signer, replaySeatedRoster(tt.issued, nil, false))
			if seedErr := writeCachedBundle(dir, cached); seedErr != nil {
				t.Fatalf("seeding the cache: %v", seedErr)
			}
			//: An origin that answers 503 is one that cannot be reached.
			svc := NewServiceWithOrigins(statusGetter{status: 503}, stubIdentity{}, vendorPub, verifiedOrigin).WithCache(dir)

			_, offline, rosterErr := svc.currentRoster(now)
			if (rosterErr == nil && offline) != tt.wantOK {
				t.Fatalf("currentRoster() = offline %t, error %v; want an offline answer = %t", offline, rosterErr, tt.wantOK)
			}
			raw, ok := svc.LastVerifiedBundle()
			if ok != tt.wantOK {
				t.Fatalf("LastVerifiedBundle() ok = %t, want %t", ok, tt.wantOK)
			}
			if tt.wantOK && !bytes.Equal(raw, cached) {
				t.Errorf("LastVerifiedBundle() = %d bytes, want the %d cached ones, verbatim", len(raw), len(cached))
			}
			if !tt.wantOK && raw != nil {
				t.Errorf("LastVerifiedBundle() = %d bytes beside ok = false, want nil", len(raw))
			}
		})
	}
}

// Test_Service_keepVerifiedBundle pins which of two accepted rosters stays: the
// newer one, whatever order two verifications finish in. At an equal instant the
// statement already held stays, and only the same statement signed again, under
// another key, replaces its bytes.
func Test_Service_keepVerifiedBundle(t *testing.T) {
	t.Parallel()

	base := time.Now().Truncate(time.Second)

	tests := []struct {
		name string
		// issued is when the second roster was signed; the first is at base.
		issued time.Time
		// relaxed makes the second roster a different statement.
		relaxed bool
		// resigned signs the second roster with the other accepted key.
		resigned bool
		// wantSecond is whether the second roster's bytes are the ones kept.
		wantSecond bool
	}{
		{name: "a newer roster replaces", issued: base.Add(time.Hour), wantSecond: true},
		{name: "the same statement signed again replaces", issued: base, resigned: true, wantSecond: true},
		{name: "another statement at the same instant does not", issued: base, relaxed: true},
		{name: "an older roster does not", issued: base.Add(-time.Hour)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			pub, priv, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatalf("generating vendor key: %v", err)
			}
			nextPub, nextPriv, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatalf("generating the next vendor key: %v", err)
			}
			signer := priv
			if tt.resigned {
				signer = nextPriv
			}
			first := signedBundle(t, priv, replaySeatedRoster(base, nil, false))
			second := signedBundle(t, signer, replaySeatedRoster(tt.issued, nil, tt.relaxed))
			want := first
			if tt.wantSecond {
				want = second
			}

			svc := (&Service{}).WithAnchors([][]byte{pub, nextPub})
			svc.keepVerifiedBundle(first)
			svc.keepVerifiedBundle(second)
			if raw, ok := svc.LastVerifiedBundle(); !ok || !bytes.Equal(raw, want) {
				t.Errorf("LastVerifiedBundle() = (%d bytes, %t), want the second roster = %t", len(raw), ok, tt.wantSecond)
			}
		})
	}
}

// Test_Service_LastVerifiedBundle_isACopy pins that a caller may overwrite what
// it was given.
func Test_Service_LastVerifiedBundle_isACopy(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		kept string
	}{
		{name: "overwriting the result changes nothing in the Service", kept: "signed bytes"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			svc := &Service{}
			svc.keepVerifiedBundle([]byte(tt.kept))
			first, _ := svc.LastVerifiedBundle()
			clear(first)
			if second, ok := svc.LastVerifiedBundle(); !ok || string(second) != tt.kept {
				t.Errorf("LastVerifiedBundle() after overwriting the first result = (%q, %t), want (%q, true)", second, ok, tt.kept)
			}
		})
	}
}

// Test_Service_LastVerifiedBundle_concurrentReaders runs a verification loop
// beside readers that write into what they are given. Its verdict is the race
// detector's, plus one of its own: every reader sees a whole signed document.
func Test_Service_LastVerifiedBundle_concurrentReaders(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		readers int
		rounds  int
	}{
		{name: "one refresher and four readers", readers: 4, rounds: 50},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			vendorPub, vendorPriv, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatalf("generating vendor key: %v", err)
			}
			now := time.Now().Truncate(time.Second)
			served := signedBundle(t, vendorPriv, replaySeatedRoster(now, nil, false))
			svc := NewServiceWithOrigins(&stubRoundTripper{bundle: served}, stubIdentity{}, vendorPub, verifiedOrigin).WithCache(t.TempDir())

			var group sync.WaitGroup
			group.Go(func() {
				for range tt.rounds {
					if _, _, rosterErr := svc.currentRoster(now); rosterErr != nil {
						t.Errorf("currentRoster() error = %v, want nil", rosterErr)
					}
				}
			})
			for range tt.readers {
				group.Go(func() {
					for range tt.rounds {
						raw, ok := svc.LastVerifiedBundle()
						if ok && !bytes.Equal(raw, served) {
							t.Errorf("LastVerifiedBundle() = %d bytes, want the whole %d-byte document", len(raw), len(served))
						}
						clear(raw)
					}
				})
			}
			group.Wait()
			if raw, ok := svc.LastVerifiedBundle(); !ok || !bytes.Equal(raw, served) {
				t.Errorf("LastVerifiedBundle() after the loop = (%d bytes, %t), want the served document", len(raw), ok)
			}
		})
	}
}
