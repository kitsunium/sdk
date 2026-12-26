// Internal tests: the grant a version-floor refusal carries.
package entitlement

import (
	"crypto/ed25519"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
)

// floorVersion is the minimum the rosters below publish.
const floorVersion string = "v2.0.0"

// belowFloorVersion is the build under test wherever a row is about the refusal.
const belowFloorVersion string = "v1.0.0"

// flooredRoster is a roster that seats sampleSubject and mandates floorVersion.
func flooredRoster(now time.Time) coreent.RosterValue {
	roster := replaySeatedRoster(now.Add(-time.Minute), nil, false)
	roster.RequiredVersion = floorVersion
	//: Every row starts from a machine only its version keeps out.
	return roster
}

// requireFloorRefusal asserts err is the floor's refusal, unchanged in what a
// caller already reads from it, and returns it.
func requireFloorRefusal(t *testing.T, err error) *UpdateRequiredError {
	t.Helper()
	var refusal *UpdateRequiredError
	if !errors.As(err, &refusal) {
		t.Fatalf("Verify() error = %v, want an *UpdateRequiredError", err)
	}
	if !errors.Is(err, coreent.ErrUpdateRequired) {
		t.Errorf("Verify() error = %v, want it to match ErrUpdateRequired", err)
	}
	if refusal.Current != belowFloorVersion || refusal.Required != floorVersion {
		t.Errorf("refusal names %q -> %q, want %q -> %q", refusal.Current, refusal.Required, belowFloorVersion, floorVersion)
	}
	//: The sentence is the one a refusal without a grant renders.
	if want := UpdateRefusal(belowFloorVersion, floorVersion).Error(); err.Error() != want {
		t.Errorf("Verify() error text = %q, want %q", err.Error(), want)
	}
	//: What the caller reads the two new fields from.
	return refusal
}

// TestVerify_FloorRefusalSince pins the date a refusal gives: the one of the first raise
// that left the build behind, whatever was published after it.
func TestVerify_FloorRefusalSince(t *testing.T) {
	//: A runner that can mint a token would send Verify down the CI path.
	t.Setenv(actionsTokenURLEnv, "")
	t.Setenv(actionsTokenBearerEnv, "")

	now := time.Now().UTC().Truncate(time.Second)
	day := func(n int) time.Time { return now.AddDate(0, 0, n) }
	type tc struct {
		name   string
		floors []coreent.FloorValue
		//: revoked takes the machine out of the roster.
		revoked bool
		want    time.Time
	}
	tests := []tc{
		{name: "a roster that records none"},
		{name: "one raise", floors: []coreent.FloorValue{{Version: "v2.0.0", At: day(-6)}}, want: day(-6)},
		{
			name:   "two raises do not move the date",
			floors: []coreent.FloorValue{{Version: "v1.5.0", At: day(-6)}, {Version: "v2.0.0", At: day(-1)}},
			want:   day(-6),
		},
		{
			name:   "in any order",
			floors: []coreent.FloorValue{{Version: "v2.0.0", At: day(-1)}, {Version: "v1.5.0", At: day(-6)}},
			want:   day(-6),
		},
		{
			name:   "a raise the build is not below",
			floors: []coreent.FloorValue{{Version: "v1.0.0", At: day(-9)}, {Version: "v2.0.0", At: day(-1)}},
			want:   day(-1),
		},
		{name: "no raise above the build", floors: []coreent.FloorValue{{Version: "v0.9.0", At: day(-9)}}},
		{name: "a raise without a date", floors: []coreent.FloorValue{{Version: "v2.0.0"}}},
		{name: "without a date, then with one", floors: []coreent.FloorValue{{Version: "v1.5.0"}, {Version: "v2.0.0", At: day(-1)}}},
		{name: "with a date, then without one", floors: []coreent.FloorValue{{Version: "v1.5.0", At: day(-6)}, {Version: "v2.0.0"}}},
		{
			name:   "a raise that is not a version",
			floors: []coreent.FloorValue{{Version: "soon"}, {Version: "v2.0.0", At: day(-1)}},
			want:   day(-1),
		},
		{name: "a date in the future, as signed", floors: []coreent.FloorValue{{Version: "v2.0.0", At: day(3)}}, want: day(3)},
		{name: "a machine that is not entitled", floors: []coreent.FloorValue{{Version: "v2.0.0", At: day(-6)}}, revoked: true, want: day(-6)},
	}
	runCase := func(t *testing.T, c tc) {
		t.Helper()
		key := ed25519.NewKeyFromSeed([]byte(strings.Repeat("v", ed25519.SeedSize)))
		roster := flooredRoster(now)
		roster.Floors = c.floors
		if c.revoked {
			roster.Subjects = nil
		}
		identity := stubIdentity{subject: sampleSubject, fingerprint: replayFingerprint}
		s := NewServiceWithGetter(stubRoundTripper{bundle: signedBundle(t, key, roster)}, identity, key.Public().(ed25519.PublicKey), &testProduct).WithVersion(belowFloorVersion)
		_, err := s.Verify(now)
		if refusal := requireFloorRefusal(t, err); !refusal.Since.Equal(c.want) {
			t.Errorf("Since = %v, want %v", refusal.Since, c.want)
		}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { runCase(t, tt) })
	}
}

// TestVerify_FloorRefusalCarriesTheGrant pins that a refusal for the version
// says what the same roster would have granted, and nothing it would not.
func TestVerify_FloorRefusalCarriesTheGrant(t *testing.T) {
	//: A runner that can mint a token would send Verify down the CI path.
	t.Setenv(actionsTokenURLEnv, "")
	t.Setenv(actionsTokenBearerEnv, "")

	now := time.Now().Truncate(time.Second)
	entitled := stubIdentity{subject: sampleSubject, fingerprint: replayFingerprint}

	tests := []struct {
		name string
		// identity is what the machine presents.
		identity stubIdentity
		// edit changes the roster before it is signed.
		edit func(roster *coreent.RosterValue)
		// offline serves the roster from the cache, with no origin answering.
		offline bool
		// wantErr is what GrantErr matches, or nil when a grant is carried.
		wantErr error
		reason  string
	}{
		{name: "an entitled machine", identity: entitled, reason: "only the version keeps it out"},
		{name: "an entitled machine, offline", identity: entitled, offline: true, reason: "the grant says where the roster came from, as any other does"},
		{
			name:     "a revoked machine",
			identity: entitled,
			edit:     func(r *coreent.RosterValue) { r.Subjects = map[string]coreent.SubjectValue{} },
			wantErr:  coreent.ErrRevoked,
			reason:   "a floor must not hide a revocation behind a grant",
		},
		{
			name:     "a subject whose term has closed",
			identity: entitled,
			edit: func(r *coreent.RosterValue) {
				r.Subjects = map[string]coreent.SubjectValue{sampleSubject: {Fingerprint: replayFingerprint, ExpiresAt: now.Add(-time.Second)}}
			},
			wantErr: coreent.ErrLicenseExpired,
			reason:  "updating would not renew it",
		},
		{
			name:     "a key the roster does not publish",
			identity: stubIdentity{subject: sampleSubject, fingerprint: "SHA256:other"},
			wantErr:  coreent.ErrKeyMismatch,
			reason:   "the key belongs to somebody else",
		},
		{
			name:     "a key that is not held",
			identity: stubIdentity{subject: sampleSubject, fingerprint: replayFingerprint, proveErr: coreent.ErrNoPossession},
			wantErr:  coreent.ErrNoPossession,
			reason:   "a published fingerprint proves nothing by itself",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vendorPub, vendorPriv, keyErr := ed25519.GenerateKey(nil)
			if keyErr != nil {
				t.Fatalf("generating vendor key: %v", keyErr)
			}
			roster := flooredRoster(now)
			if tt.edit != nil {
				tt.edit(&roster)
			}
			served := signedBundle(t, vendorPriv, roster)
			dir := t.TempDir()
			if tt.offline {
				if err := writeCachedBundle(dir, served); err != nil {
					t.Fatalf("planting the cached bundle: %v", err)
				}
			}
			svc := NewServiceWithOrigins(stubRoundTripper{bundle: served, fail: tt.offline}, tt.identity, vendorPub, verifiedOrigin).
				WithCache(dir).WithVersion(belowFloorVersion)

			grant, err := svc.Verify(now)
			if grant != (coreent.GrantValue{}) {
				t.Errorf("Verify() grant = %+v, want none: the refusal stands (%s)", grant, tt.reason)
			}
			refusal := requireFloorRefusal(t, err)

			if tt.wantErr != nil {
				if refusal.Grant != nil {
					t.Errorf("refusal.Grant = %+v, want nil (%s)", refusal.Grant, tt.reason)
				}
				if !errors.Is(refusal.GrantErr, tt.wantErr) {
					t.Errorf("refusal.GrantErr = %v, want %v (%s)", refusal.GrantErr, tt.wantErr, tt.reason)
				}
				//: A caller dispatching on sentinels must see one answer.
				if errors.Is(err, tt.wantErr) {
					t.Errorf("Verify() error matches %v, want only ErrUpdateRequired (%s)", tt.wantErr, tt.reason)
				}
				return
			}
			if refusal.GrantErr != nil || refusal.Grant == nil {
				t.Fatalf("refusal = (%+v, %v), want a grant and no error (%s)", refusal.Grant, refusal.GrantErr, tt.reason)
			}
			//: The build the floor accepts gets the grant the refusal carried.
			want, verifyErr := svc.WithVersion(floorVersion).Verify(now)
			if verifyErr != nil {
				t.Fatalf("Verify() at the floor: error = %v, want nil", verifyErr)
			}
			if *refusal.Grant != want {
				t.Errorf("refusal.Grant = %+v, want %+v (%s)", *refusal.Grant, want, tt.reason)
			}
			if refusal.Grant.Offline != tt.offline {
				t.Errorf("refusal.Grant.Offline = %t, want %t (%s)", refusal.Grant.Offline, tt.offline, tt.reason)
			}
		})
	}
}

// TestVerify_FloorRefusalInCI pins both CI answers: a proven run carries its
// seat, and a runner with neither seat nor key says which it lacks.
func TestVerify_FloorRefusalInCI(t *testing.T) {
	//: Both variables, so the run is seen as CI whatever the environment says.
	t.Setenv(actionsTokenURLEnv, "https://pipelines.actions.githubusercontent.com/token")
	t.Setenv(actionsTokenBearerEnv, "runner-secret")

	tests := []struct {
		name string
		// accounts is the roster's CI block.
		accounts map[string]coreent.CIEntitlementValue
		// relaxed lets a run without a seat fall back to a device key.
		relaxed bool
		// wantErr is what GrantErr matches, or nil when the seat is carried.
		wantErr error
		reason  string
	}{
		{name: "a proven run", accounts: map[string]coreent.CIEntitlementValue{"42": {}}, reason: "the seat is what the update would give back"},
		{name: "no seat", wantErr: coreent.ErrCINotEntitled, reason: "a strict roster requires the seat"},
		{name: "no seat and no key", relaxed: true, wantErr: coreent.ErrNoLicense, reason: "a relaxed roster falls back to a key this runner does not hold"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vendorPub, vendorPriv, keyErr := ed25519.GenerateKey(nil)
			if keyErr != nil {
				t.Fatalf("generating vendor key: %v", keyErr)
			}
			now := time.Now().Truncate(time.Second)
			roster := flooredRoster(now)
			roster.CIAccounts, roster.CIRelaxed = tt.accounts, tt.relaxed
			served := string(signedBundle(t, vendorPriv, roster))
			world := newSeatWorld(t)
			token := world.mint(t, now.Add(-time.Minute), now.Add(4*time.Minute), "42", testProduct.CIAudience)

			answer := func(body string) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			}
			svc := NewServiceWithGetter(stubGet(func(url string) (*http.Response, error) {
				//: One getter serves both documents a run needs.
				if url == ActionsJWKSURL {
					return answer(string(world.jwks))
				}
				return answer(served)
			}), stubIdentity{discoverErr: coreent.ErrNoLicense}, vendorPub, &testProduct).
				WithBearerFetch(func(string, string) (*http.Response, error) { return answer(`{"value":"` + token + `"}`) }).
				WithVersion(belowFloorVersion)

			_, err := svc.Verify(now)
			refusal := requireFloorRefusal(t, err)
			if tt.wantErr != nil {
				if refusal.Grant != nil || !errors.Is(refusal.GrantErr, tt.wantErr) {
					t.Errorf("refusal = (%+v, %v), want no grant and %v (%s)", refusal.Grant, refusal.GrantErr, tt.wantErr, tt.reason)
				}
				return
			}
			if refusal.GrantErr != nil || refusal.Grant == nil {
				t.Fatalf("refusal = (%+v, %v), want the seat and no error (%s)", refusal.Grant, refusal.GrantErr, tt.reason)
			}
			if refusal.Grant.CI.ID != "42" || !refusal.Grant.NotAfter.Equal(now.Add(4*time.Minute)) {
				t.Errorf("refusal.Grant = %+v, want account 42's seat, bounded by its token (%s)", *refusal.Grant, tt.reason)
			}
		})
	}
}

// TestUpdateRefusal_CarriesNoGrant pins that a refusal built by hand claims
// neither a grant nor a reason for not having one.
func TestUpdateRefusal_CarriesNoGrant(t *testing.T) {
	t.Parallel()

	var refusal *UpdateRequiredError
	if !errors.As(UpdateRefusal(belowFloorVersion, floorVersion), &refusal) {
		t.Fatal("UpdateRefusal() is not an *UpdateRequiredError")
	}
	if refusal.Grant != nil || refusal.GrantErr != nil {
		t.Errorf("UpdateRefusal() = (%+v, %v), want neither: no roster was read", refusal.Grant, refusal.GrantErr)
	}
}
