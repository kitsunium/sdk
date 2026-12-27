// Internal tests: the rights and the seats an access point signs.
package entitlement

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
)

// provenSeat is what a CI run proves to a roster that lists its account.
func provenSeat(t *testing.T) (coreent.GrantValue, error) {
	t.Helper()
	t.Setenv(actionsTokenURLEnv, "https://pipelines.actions.githubusercontent.com/token")
	t.Setenv(actionsTokenBearerEnv, "runner-secret")
	//: The token is judged on the wall clock.
	now := time.Now().UTC().Truncate(time.Second)
	world := newSeatWorld(t)
	token := world.mint(t, now.Add(-time.Minute), now.Add(4*time.Minute), "42", testProduct.CIAudience)
	answer := func(body string) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	svc := NewServiceWithGetter(stubGet(func(string) (*http.Response, error) { return answer(string(world.jwks)) }), stubIdentity{}, nil, &testProduct).
		WithBearerFetch(func(string, string) (*http.Response, error) { return answer(`{"value":"` + token + `"}`) })
	return svc.ciSeat(&coreent.RosterValue{
		IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(10 * time.Hour),
		CIAccounts: map[string]coreent.CIEntitlementValue{"42": {}},
	}, now)
}

// TestGrant_NoRightsListGrantsAll pins that whoever signs no list takes nothing away: an
// access point that knows no rights, a roster, and the seat of a CI run.
func TestGrant_NoRightsListGrantsAll(t *testing.T) {
	outsideCI(t)
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	requireAll := func(t *testing.T, grant coreent.GrantValue, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("no grant: %v", err)
		}
		if _, listed := grant.Rights.Names(); listed || !grant.HasRight("report") || grant.Seats != 0 {
			t.Errorf("grant = %+v, want every right, no list and no number of seats", grant)
		}
	}
	t.Run("an access point", func(t *testing.T) {
		grant, err := newBench(t, now).service.Verify(now)
		requireAll(t, grant, err)
		if !grant.Endpoint {
			t.Error("the roster decided, want the access point")
		}
	})
	t.Run("a roster", func(t *testing.T) {
		grant, err := newBench(t, now).service.WithEndpoint(EndpointValue{}).Verify(now)
		requireAll(t, grant, err)
	})
	t.Run("a CI seat", func(t *testing.T) {
		grant, err := provenSeat(t)
		requireAll(t, grant, err)
	})
}

// TestVerify_SignedRights pins what each form of the two members gives. One that cannot
// be read never becomes a license without a list, nor hands the machine to the roster,
// which has none.
func TestVerify_SignedRights(t *testing.T) {
	outsideCI(t)
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name          string
		rights, seats string
		want          []string
		wantSeats     int
	}{
		{name: "two rights and five seats", rights: `["report","export"]`, seats: `5`, want: []string{"export", "report"}, wantSeats: 5},
		{name: "a right this build does not know", rights: `["later","report"]`, want: []string{"later", "report"}},
		{name: "an empty list", rights: `[]`},
		{name: "null", rights: `null`, seats: `null`},
		{name: "a text", rights: `"report"`, seats: `"5"`},
		{name: "an object", rights: `{"report":true}`, seats: `{}`},
		{name: "a list with something else in it", rights: `["report",1]`, seats: `1.5`},
		{name: "a list with a null in it", rights: `["report",null]`, seats: `-1`, want: []string{"report"}},
		{name: "seats past any number", rights: `["report"]`, seats: `99999999999999999999`, want: []string{"report"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newBench(t, now)
			b.point.answer.Rights = json.RawMessage(tt.rights)
			//: Left out when the row says nothing of it.
			if tt.seats != "" {
				b.point.answer.Seats = json.RawMessage(tt.seats)
			}
			requireRights := func(offline bool) {
				t.Helper()
				grant, err := b.service.Verify(now)
				if err != nil || !grant.Endpoint || grant.Offline != offline {
					t.Fatalf("Verify() = %+v, %v, want the access point's grant, kept: %t", grant, err, offline)
				}
				names, listed := grant.Rights.Names()
				if !listed || !slices.Equal(names, tt.want) || grant.Seats != tt.wantSeats {
					t.Errorf("rights = %q, listed %t, seats %d, want %q and %d", names, listed, grant.Seats, tt.want, tt.wantSeats)
				}
				if grant.HasRight("report") != slices.Contains(tt.want, "report") || grant.HasRight("other") {
					t.Errorf("HasRight() does not follow the list %q", tt.want)
				}
			}
			requireRights(false)
			//: The answer kept says the same during an outage.
			b.point.down = true
			requireRights(true)
		})
	}
}

// TestVerify_RightsBesideARefusal pins that rights entitle nobody by themselves, and that
// a version refusal carries them like the rest of the grant.
func TestVerify_RightsBesideARefusal(t *testing.T) {
	outsideCI(t)
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	b := newBench(t, now)
	b.point.answer.Rights = json.RawMessage(`["report"]`)
	b.origin.bundle = signedBundle(t, b.vendor, flooredRoster(now))
	_, err := b.service.WithVersion(belowFloorVersion).Verify(now)
	refusal := requireFloorRefusal(t, err)
	if refusal.Grant == nil || !refusal.Grant.HasRight("report") || refusal.Grant.HasRight("export") {
		t.Errorf("refusal.Grant = %+v, want the one right signed", refusal.Grant)
	}

	revoked := newBench(t, now)
	revoked.point.answer.Status = answerRevoked
	revoked.point.answer.Rights = json.RawMessage(`["report"]`)
	grant, err := revoked.service.Verify(now)
	if !errors.Is(err, coreent.ErrRevoked) || grant.HasRight("report") {
		t.Errorf("Verify() = %+v, %v, want %v and no right", grant, err, coreent.ErrRevoked)
	}
}

// TestVerify_RightsAsWritten pins the two members as they travel. The signed text is
// written here and not by the type that reads it, and goes through a verification, then
// through another process that has the cache's copy alone.
func TestVerify_RightsAsWritten(t *testing.T) {
	outsideCI(t)
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		members    string
		wantListed bool
		wantReport bool
		wantSeats  int
	}{
		{name: "a list and seats", members: `"rights":["report"],"seats":3,`, wantListed: true, wantReport: true, wantSeats: 3},
		{name: "null", members: `"rights":null,"seats":null,`, wantListed: true},
		{name: "an empty list", members: `"rights":[],`, wantListed: true},
		{name: "neither", wantReport: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newBench(t, now)
			document := []byte(`{` + tt.members + `"audience":"` + pointAudience + `","challenge":"` + pointChallenge +
				`","subject":{"kind":"device","id":"` + sampleSubject + `","fingerprint":"` + replayFingerprint +
				`"},"status":"active","issuedAt":"2027-03-01T12:00:00Z","validUntil":"2027-03-02T12:00:00Z"}`)
			signature := ed25519.Sign(b.point.key, append([]byte("widget licence v1 grant\n"), document...))
			sealed, sealErr := json.Marshal(map[string]any{"keyId": "k1", "grant": document, "signature": signature})
			if sealErr != nil {
				t.Fatal(sealErr)
			}
			b.point.body = sealed
			cache := t.TempDir()
			requireGrant := func(service *Service, offline bool) {
				t.Helper()
				grant, err := service.Verify(now)
				if err != nil || !grant.Endpoint || grant.Offline != offline {
					t.Fatalf("Verify() = %+v, %v, want the access point's grant, kept: %t", grant, err, offline)
				}
				if _, listed := grant.Rights.Names(); listed != tt.wantListed || grant.HasRight("report") != tt.wantReport || grant.Seats != tt.wantSeats {
					t.Errorf("grant = %+v, want a list: %t, the right: %t, seats: %d", grant, tt.wantListed, tt.wantReport, tt.wantSeats)
				}
			}
			requireGrant(b.verifier().WithCache(cache), false)
			b.point.down = true
			requireGrant(b.verifier().WithCache(cache), true)
		})
	}
}
