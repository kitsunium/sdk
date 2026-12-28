// Internal tests: a floor history the reader cannot make sense of.
package entitlement

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
	"time"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
)

// signedRosterWith signs a roster whose named member is replaced by the JSON text given,
// so that a row can publish what the Go values cannot spell.
func signedRosterWith(t *testing.T, priv ed25519.PrivateKey, roster coreent.RosterValue, member, value string) []byte {
	t.Helper()
	encoded, err := json.Marshal(roster)
	if err != nil {
		t.Fatalf("marshalling roster: %v", err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &members); err != nil {
		t.Fatalf("reading the roster back: %v", err)
	}
	members[member] = json.RawMessage(value)
	raw, err := json.Marshal(members)
	if err != nil {
		t.Fatalf("marshalling the edited roster: %v", err)
	}
	bundle, err := json.Marshal(BundleValue{
		Payload:   base64.StdEncoding.EncodeToString(raw),
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, raw)),
	})
	if err != nil {
		t.Fatalf("marshalling bundle: %v", err)
	}
	//: Signed over the edited bytes: the vendor published this.
	return bundle
}

// TestVerify_FloorHistoryUnreadable pins that the history of raises, which refuses nobody,
// cannot take the roster that carries it out of use.
func TestVerify_FloorHistoryUnreadable(t *testing.T) {
	//: A runner that can mint a token would send Verify down the CI path.
	t.Setenv(actionsTokenURLEnv, "")
	t.Setenv(actionsTokenBearerEnv, "")

	now := time.Now().UTC().Truncate(time.Second)
	raised := now.AddDate(0, 0, -1)
	//: A raise the reader can make sense of, to stand beside one it cannot.
	good := `{"v":"v2.0.0","at":"` + raised.Format(time.RFC3339) + `"}`
	type tc struct {
		name string
		//: history is the JSON the roster publishes under minvs.
		history string
		want    time.Time
	}
	tests := []tc{
		{name: "a date that is not one", history: `[{"v":"v2.0.0","at":"yesterday"}]`},
		{name: "an empty date", history: `[{"v":"v2.0.0","at":""}]`},
		{name: "a date that is a number", history: `[{"v":"v2.0.0","at":12}]`},
		{name: "an unreadable date beside a readable one", history: `[{"v":"v1.5.0","at":"yesterday"},` + good + `]`},
		{name: "a raise that is a string", history: `["v2.0.0",` + good + `]`, want: raised},
		{name: "a raise that is a number", history: `[7,` + good + `]`, want: raised},
		{name: "a raise that is a list", history: `[[],` + good + `]`, want: raised},
		{name: "a version that is not text", history: `[{"v":2,"at":"2020-01-01T00:00:00Z"},` + good + `]`, want: raised},
		{name: "a history that is a string", history: `"v2.0.0"`},
		{name: "a history that is a number", history: `3`},
		{name: "a history that is one raise, not a list", history: good},
	}
	runCase := func(t *testing.T, c tc) {
		t.Helper()
		key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
		bundle := signedRosterWith(t, key, flooredRoster(now), "minvs", c.history)
		identity := stubIdentity{subject: sampleSubject, fingerprint: replayFingerprint}
		s := NewServiceWithGetter(stubRoundTripper{bundle: bundle}, identity, key.Public().(ed25519.PublicKey), &testProduct).WithVersion(belowFloorVersion)
		_, err := s.Verify(now)
		refusal := requireFloorRefusal(t, err)
		if !refusal.Since.Equal(c.want) {
			t.Errorf("Since = %v, want %v", refusal.Since, c.want)
		}
		//: The rest of the roster applied: the machine is seated in it.
		if refusal.Grant == nil {
			t.Errorf("Grant = nil (GrantErr %v), want the grant the roster gives", refusal.GrantErr)
		}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { runCase(t, tt) })
	}
}

// TestParseRoster_OtherFieldsStayStrict pins that only the history is read leniently.
func TestParseRoster_OtherFieldsStayStrict(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	type tc struct {
		name   string
		member string
		value  string
	}
	tests := []tc{
		{name: "the signing date", member: "iat", value: `"yesterday"`},
		{name: "the roster's term", member: "exp", value: `"tomorrow"`},
		{name: "the floor", member: "minv", value: `2`},
		{name: "a subject's term", member: "subjects", value: `{"` + sampleSubject + `":{"fp":"x","exp":"never"}}`},
	}
	runCase := func(t *testing.T, c tc) {
		t.Helper()
		key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
		payload, signature, err := decodeBundle(signedRosterWith(t, key, flooredRoster(now), c.member, c.value))
		if err != nil {
			t.Fatalf("decodeBundle() error = %v", err)
		}
		roster, err := ParseRoster(payload, signature, key.Public().(ed25519.PublicKey), now)
		if roster != nil || !errors.Is(err, coreent.ErrRosterUnreachable) {
			t.Errorf("ParseRoster() = %v, %v, want no roster and ErrRosterUnreachable", roster, err)
		}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, tt)
		})
	}
}
