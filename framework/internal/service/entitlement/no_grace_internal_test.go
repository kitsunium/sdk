// Internal tests: a roster that signs no grace. Nothing here names what a grace added, so
// this file can be run against the code of before it.
package entitlement

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"testing"
	"time"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
)

// TestVerify_NoGraceFieldUnchanged pins that a roster written before the grace existed is
// decided as it was: the term's end is the end, and a subject is written as it was.
func TestVerify_NoGraceFieldUnchanged(t *testing.T) {
	//: A runner that can mint a token would send Verify down the CI path.
	t.Setenv(actionsTokenURLEnv, "")
	t.Setenv(actionsTokenBearerEnv, "")

	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	issued := now.Add(-time.Minute)
	window := issued.Add(10 * time.Hour)
	tests := []struct {
		name string
		// entry is the subject as the JSON of an earlier publisher.
		entry    string
		notAfter time.Time
		want     error
	}{
		{name: "no term at all", entry: `{"fp":"` + replayFingerprint + `"}`, notAfter: window},
		{name: "a zero term", entry: `{"fp":"` + replayFingerprint + `","exp":"0001-01-01T00:00:00Z"}`, notAfter: window},
		{name: "a term far away", entry: `{"fp":"` + replayFingerprint + `","exp":"2027-06-01T00:00:00Z"}`, notAfter: window},
		{name: "a term that ends first", entry: `{"fp":"` + replayFingerprint + `","exp":"2027-03-01T13:00:00Z"}`, notAfter: now.Add(time.Hour)},
		{name: "the last instant of a term", entry: `{"fp":"` + replayFingerprint + `","exp":"2027-03-01T12:00:00Z"}`, notAfter: now},
		{name: "just after a term", entry: `{"fp":"` + replayFingerprint + `","exp":"2027-03-01T11:59:59.999999999Z"}`, want: coreent.ErrLicenseExpired},
		{name: "long after a term", entry: `{"fp":"` + replayFingerprint + `","exp":"2026-03-01T12:00:00Z"}`, want: coreent.ErrLicenseExpired},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vendor := newKey('v')
			served := signedRosterWith(t, vendor, replaySeatedRoster(issued, nil, false), "subjects", `{"`+sampleSubject+`":`+tt.entry+`}`)
			svc := NewServiceWithGetter(stubRoundTripper{bundle: served},
				stubIdentity{subject: sampleSubject, fingerprint: replayFingerprint}, vendor.Public().(ed25519.PublicKey), &testProduct)
			grant, err := svc.Verify(now)
			if !errors.Is(err, tt.want) {
				t.Fatalf("Verify() error = %v, want %v", err, tt.want)
			}
			if tt.want != nil {
				return
			}
			if grant.Subject != sampleSubject || !grant.VerifiedAt.Equal(now) || !grant.NotAfter.Equal(tt.notAfter) {
				t.Errorf("Verify() = %+v, want a grant until %v", grant, tt.notAfter)
			}
		})
	}

	raw, err := json.Marshal(coreent.SubjectValue{Fingerprint: replayFingerprint, ExpiresAt: now})
	if want := `{"fp":"` + replayFingerprint + `","exp":"2027-03-01T12:00:00Z"}`; err != nil || string(raw) != want {
		t.Errorf("a subject is written %s, %v, want %s", raw, err, want)
	}
}
