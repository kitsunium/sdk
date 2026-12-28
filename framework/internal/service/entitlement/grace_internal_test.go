// Internal tests: a term that comes to its end, and the grace a vendor signs after it.
package entitlement

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
)

const (
	// graceNotice is the notice of the product under test.
	graceNotice time.Duration = 5 * time.Hour
	// graceLength is how long the vendor under test serves after a term.
	graceLength time.Duration = 3 * time.Hour
)

// termed is the sample subject with the two dates given.
func termed(expires, graceEnds time.Time) coreent.SubjectValue {
	return coreent.SubjectValue{Fingerprint: replayFingerprint, ExpiresAt: expires, GraceEndsAt: graceEnds}
}

// publishTerm has the origin serve a roster signed at issued that seats subject.
func (b *bench) publishTerm(t *testing.T, issued time.Time, subject coreent.SubjectValue) {
	t.Helper()
	roster := replaySeatedRoster(issued, nil, false)
	roster.Subjects[sampleSubject] = subject
	b.origin.bundle = signedBundle(t, b.vendor, roster)
}

// signedDate is a date as an access point signs it.
func signedDate(date time.Time) json.RawMessage {
	return json.RawMessage(`"` + date.Format(time.RFC3339Nano) + `"`)
}

// earliest is the first of the instants given.
func earliest(first time.Time, others ...time.Time) time.Time {
	for _, other := range others {
		if other.Before(first) {
			first = other
		}
	}
	return first
}

// TestVerify_ExpiryStates walks a term to its end and through its grace on a made-up
// clock, at the exact bounds, as the roster says it and as an access point does.
func TestVerify_ExpiryStates(t *testing.T) {
	outsideCI(t)
	expires := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	graceEnds := expires.Add(graceLength)
	type tc struct {
		name string
		at   time.Time
		want coreent.TermState
		over bool
	}
	tests := []tc{
		{name: "long before", at: expires.Add(-90 * 24 * time.Hour), want: coreent.TermActive},
		{name: "just before the notice", at: expires.Add(-graceNotice - time.Nanosecond), want: coreent.TermActive},
		{name: "the notice begins", at: expires.Add(-graceNotice), want: coreent.TermExpiringSoon},
		{name: "the last instant of the term", at: expires, want: coreent.TermExpiringSoon},
		{name: "just after the term", at: expires.Add(time.Nanosecond), want: coreent.TermInGrace},
		{name: "just before the grace ends", at: graceEnds.Add(-time.Nanosecond), want: coreent.TermInGrace},
		{name: "the last instant of the grace", at: graceEnds, want: coreent.TermInGrace},
		{name: "just after the grace", at: graceEnds.Add(time.Nanosecond), over: true},
	}
	requireState := func(t *testing.T, c tc, grant coreent.GrantValue, err error, window time.Time) {
		t.Helper()
		if c.over {
			if !errors.Is(err, coreent.ErrLicenseExpired) || grant != (coreent.GrantValue{}) {
				t.Errorf("Verify() = %+v, %v, want no grant and %v", grant, err, coreent.ErrLicenseExpired)
			}
			return
		}
		if err != nil {
			t.Fatalf("Verify() error = %v, want a grant", err)
		}
		if grant.State != c.want || !grant.ExpiresAt.Equal(expires) || !grant.GraceEndsAt.Equal(graceEnds) {
			t.Errorf("grant = state %d, %v, %v, want state %d, %v, %v",
				grant.State, grant.ExpiresAt, grant.GraceEndsAt, c.want, expires, graceEnds)
		}
		//: The grace never carries a grant past what else bounds it.
		if want := earliest(window, c.at.Add(coreent.RosterLifetime), graceEnds); !grant.NotAfter.Equal(want) {
			t.Errorf("NotAfter = %v, want %v", grant.NotAfter, want)
		}
	}
	byRoster := func(t *testing.T, c tc) {
		b := newBench(t, c.at)
		b.publishTerm(t, c.at.Add(-time.Minute), termed(expires, graceEnds))
		grant, err := b.service.WithEndpoint(EndpointValue{}).WithExpiryNotice(graceNotice).Verify(c.at)
		requireState(t, c, grant, err, c.at.Add(-time.Minute).Add(10*time.Hour))
	}
	byEndpoint := func(t *testing.T, c tc) {
		b := newBench(t, c.at)
		//: Both are drawn from one state, as an access point requires.
		b.publishTerm(t, c.at.Add(-time.Minute), termed(expires, graceEnds))
		b.point.answer.ExpiresAt, b.point.answer.GraceEndsAt = expires, signedDate(graceEnds)
		if c.over {
			b.point.answer.Status = answerExpired
		}
		grant, err := b.service.WithExpiryNotice(graceNotice).Verify(c.at)
		window := c.at.Add(24 * time.Hour)
		//: At its very last instant an answer is over, as it was without a grace, and
		//: the roster says the same of the machine.
		if c.at.Equal(graceEnds) {
			window = c.at.Add(-time.Minute).Add(10 * time.Hour)
		}
		requireState(t, c, grant, err, window)
		if err == nil && grant.Endpoint == c.at.Equal(graceEnds) {
			t.Errorf("Endpoint = %t, want the access point to decide until the last instant", grant.Endpoint)
		}
	}
	for _, tt := range tests {
		t.Run("roster/"+tt.name, func(t *testing.T) { byRoster(t, tt) })
		t.Run("access point/"+tt.name, func(t *testing.T) { byEndpoint(t, tt) })
	}
}

// TestVerify_GraceComposition pins what a grace changes beside everything else that can
// refuse, or be silent.
func TestVerify_GraceComposition(t *testing.T) {
	outsideCI(t)
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	expired, graceEnds := now.Add(-time.Hour), now.Add(time.Hour)

	tests := []struct {
		name  string
		apply func(t *testing.T, b *bench)
		want  error
		// grant is checked when want is nil.
		grant func(grant coreent.GrantValue) bool
	}{
		{
			name: "an access point that says expired beside a grace",
			apply: func(_ *testing.T, b *bench) {
				b.point.answer.Status = answerExpired
				b.point.answer.ExpiresAt, b.point.answer.GraceEndsAt = expired, signedDate(graceEnds)
			},
			want: coreent.ErrLicenseExpired,
		},
		{
			name: "an access point that says active after the grace",
			apply: func(t *testing.T, b *bench) {
				t.Helper()
				b.point.answer.ExpiresAt, b.point.answer.GraceEndsAt = expired, signedDate(now.Add(-time.Minute))
				b.publishTerm(t, now.Add(-time.Minute), termed(expired, now.Add(-time.Minute)))
			},
			want: coreent.ErrLicenseExpired,
		},
		{
			name: "an access point that does not know the grace leaves it to the roster",
			apply: func(_ *testing.T, b *bench) {
				b.point.answer.ExpiresAt = expired
			},
			grant: func(g coreent.GrantValue) bool { return !g.Endpoint && g.State == coreent.TermInGrace },
		},
		{
			name: "the answer kept before an outage",
			apply: func(t *testing.T, b *bench) {
				t.Helper()
				b.point.answer.ExpiresAt, b.point.answer.GraceEndsAt = expired, signedDate(graceEnds)
				if _, err := b.service.Verify(now); err != nil {
					t.Fatalf("the first Verify() error = %v, want a grant", err)
				}
				b.point.down, b.origin.fail = true, true
			},
			grant: func(g coreent.GrantValue) bool {
				return g.Endpoint && g.Offline && g.State == coreent.TermInGrace && g.NotAfter.Equal(graceEnds)
			},
		},
		{
			name: "no notice is asked for, and the grace is said",
			apply: func(_ *testing.T, b *bench) {
				b.service.WithEndpoint(EndpointValue{})
			},
			grant: func(g coreent.GrantValue) bool { return g.State == coreent.TermInGrace },
		},
		{
			name: "two readings of one roster compare equal, whatever its time zone",
			apply: func(t *testing.T, b *bench) {
				t.Helper()
				zone := time.FixedZone("", 2*60*60)
				b.publishTerm(t, now.Add(-time.Minute), termed(expired.In(zone), graceEnds.In(zone)))
				b.service.WithEndpoint(EndpointValue{})
			},
			grant: func(g coreent.GrantValue) bool {
				return g.ExpiresAt == expired && g.GraceEndsAt == graceEnds && g.NotAfter == graceEnds
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newBench(t, now)
			b.publishTerm(t, now.Add(-time.Minute), termed(expired, graceEnds))
			tt.apply(t, b)
			grant, err := b.service.Verify(now)
			if !errors.Is(err, tt.want) {
				t.Fatalf("Verify() error = %v, want %v", err, tt.want)
			}
			if tt.want == nil && !tt.grant(grant) {
				t.Errorf("Verify() grant = %+v", grant)
			}
		})
	}
}

// TestVerify_AnswerGraceAsWritten pins the grace of an answer as it travels. The signed
// text is written here and not by the type that reads it. One that is no date leaves an
// active answer undecided, and never undoes a refusal: not when it is given, and not when
// another process reads it back from the cache.
func TestVerify_AnswerGraceAsWritten(t *testing.T) {
	outsideCI(t)
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	expired, graceEnds := now.Add(-time.Hour), now.Add(time.Hour)

	tests := []struct {
		name   string
		status string
		term   time.Time
		// member is the grace as signed, with its comma, or nothing.
		member string
		want   error
		// undecided is whether the roster decides instead.
		undecided bool
		graceEnds time.Time
	}{
		{name: "expired beside a text", status: "expired", term: expired, member: `"graceEndsAt":"a week",`, want: coreent.ErrLicenseExpired},
		{name: "expired beside a number", status: "expired", term: expired, member: `"graceEndsAt":7,`, want: coreent.ErrLicenseExpired},
		{name: "revoked beside a text", status: "revoked", term: expired, member: `"graceEndsAt":"a week",`, want: coreent.ErrRevoked},
		{name: "revoked beside an object", status: "revoked", term: expired, member: `"graceEndsAt":{},`, want: coreent.ErrRevoked},
		{name: "active beside a text", status: "active", term: expired, member: `"graceEndsAt":"a week",`, undecided: true},
		{name: "active beside a number, its term not over", status: "active", term: graceEnds, member: `"graceEndsAt":7,`, undecided: true},
		{name: "active beside a date", status: "active", term: expired, member: `"graceEndsAt":"2027-03-01T15:00:00+02:00",`, graceEnds: graceEnds},
		{name: "active beside null", status: "active", term: graceEnds, member: `"graceEndsAt":null,`},
		{name: "active beside nothing", status: "active", term: graceEnds},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newBench(t, now)
			//: A roster that would entitle this machine.
			b.publishTerm(t, now.Add(-time.Minute), termed(expired, graceEnds))
			document := []byte(`{` + tt.member + `"audience":"` + pointAudience + `","challenge":"` + pointChallenge +
				`","subject":{"kind":"device","id":"` + sampleSubject + `","fingerprint":"` + replayFingerprint +
				`"},"status":"` + tt.status + `","expiresAt":"` + tt.term.Format(time.RFC3339) +
				`","issuedAt":"2027-03-01T12:00:00Z","validUntil":"2027-03-02T12:00:00Z"}`)
			signature := ed25519.Sign(b.point.key, append([]byte("widget licence v1 grant\n"), document...))
			sealed, sealErr := json.Marshal(map[string]any{"keyId": "k1", "grant": document, "signature": signature})
			if sealErr != nil {
				t.Fatal(sealErr)
			}
			b.point.body = sealed
			cache := t.TempDir()
			requireVerdict := func(when string) {
				t.Helper()
				grant, err := b.verifier().WithCache(cache).Verify(now)
				if !errors.Is(err, tt.want) {
					t.Fatalf("%s, Verify() = %+v, %v, want the error %v", when, grant, err, tt.want)
				}
				if tt.want != nil {
					return
				}
				if grant.Endpoint == tt.undecided {
					t.Errorf("%s, Endpoint = %t, want the roster to decide: %t", when, grant.Endpoint, tt.undecided)
				}
				if !tt.undecided && !grant.GraceEndsAt.Equal(tt.graceEnds) {
					t.Errorf("%s, GraceEndsAt = %v, want %v", when, grant.GraceEndsAt, tt.graceEnds)
				}
			}
			requireVerdict("asked")
			b.point.down = true
			requireVerdict("kept")
		})
	}
}

// TestVerify_RevokedDuringGrace pins that a grace keeps nobody who was taken out: not by
// the roster, not by the access point, and not by an answer kept from before.
func TestVerify_RevokedDuringGrace(t *testing.T) {
	outsideCI(t)
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	expired, graceEnds := now.Add(-time.Hour), now.Add(time.Hour)

	tests := []struct {
		name   string
		revoke func(t *testing.T, b *bench)
	}{
		{name: "out of the roster", revoke: func(t *testing.T, b *bench) {
			t.Helper()
			b.service.WithEndpoint(EndpointValue{})
			b.publish(t, now, false)
		}},
		{name: "by the access point, whatever the roster and the dates say", revoke: func(_ *testing.T, b *bench) {
			b.point.answer.Status = answerRevoked
		}},
		{name: "out of the roster, with a yes kept from before", revoke: func(t *testing.T, b *bench) {
			t.Helper()
			b.point.down = true
			b.publish(t, now.Add(time.Second), false)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newBench(t, now)
			b.publishTerm(t, now.Add(-time.Minute), termed(expired, graceEnds))
			b.point.answer.ExpiresAt, b.point.answer.GraceEndsAt = expired, signedDate(graceEnds)
			//: The control: in grace, and entitled.
			if grant, err := b.service.Verify(now); err != nil || grant.State != coreent.TermInGrace {
				t.Fatalf("Verify() before = %+v, %v, want a grant in grace", grant, err)
			}
			tt.revoke(t, b)
			if _, err := b.service.Verify(now.Add(2 * time.Second)); !errors.Is(err, coreent.ErrRevoked) {
				t.Errorf("Verify() error = %v, want %v", err, coreent.ErrRevoked)
			}
		})
	}
}

// TestVerify_GraceBelowTheFloor pins that a version refusal says of a machine in grace
// what it says of any other: the grant it would have.
func TestVerify_GraceBelowTheFloor(t *testing.T) {
	outsideCI(t)
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	vendor := newKey('v')
	roster := flooredRoster(now)
	roster.Subjects[sampleSubject] = termed(now.Add(-time.Hour), now.Add(time.Hour))
	svc := NewServiceWithGetter(stubRoundTripper{bundle: signedBundle(t, vendor, roster)},
		stubIdentity{subject: sampleSubject, fingerprint: replayFingerprint}, vendor.Public().(ed25519.PublicKey), &testProduct).
		WithVersion(belowFloorVersion)
	_, err := svc.Verify(now)
	refusal := requireFloorRefusal(t, err)
	if refusal.Grant == nil || refusal.Grant.State != coreent.TermInGrace {
		t.Errorf("refusal = (%+v, %v), want a grant in grace", refusal.Grant, refusal.GrantErr)
	}
}

// Test_Service_CachedStatus_grace pins that a status shows the grace Verify grants, and
// refuses when Verify does.
func Test_Service_CachedStatus_grace(t *testing.T) {
	t.Parallel()

	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		subject coreent.SubjectValue
		want    coreent.TermState
		wantErr error
	}{
		{name: "expiring soon", subject: termed(now.Add(graceNotice), time.Time{}), want: coreent.TermExpiringSoon},
		{name: "in grace", subject: termed(now.Add(-time.Hour), now.Add(time.Hour)), want: coreent.TermInGrace},
		{name: "after the grace", subject: termed(now.Add(-time.Hour), now.Add(-time.Second)), wantErr: coreent.ErrLicenseExpired},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			vendor, dir := newKey('v'), t.TempDir()
			roster := replaySeatedRoster(now.Add(-time.Minute), nil, false)
			roster.Subjects[sampleSubject] = tt.subject
			if err := writeCachedBundle(dir, signedBundle(t, vendor, roster)); err != nil {
				t.Fatalf("planting the cached bundle: %v", err)
			}
			svc := NewServiceWithOrigins(unusedGetter(t), stubIdentity{subject: sampleSubject, fingerprint: replayFingerprint},
				vendor.Public().(ed25519.PublicKey), verifiedOrigin).WithCache(dir).WithExpiryNotice(graceNotice)
			status, err := svc.CachedStatus(now)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("CachedStatus() error = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				return
			}
			if status.State != tt.want || status.ExpiresAt != tt.subject.ExpiresAt || status.GraceEndsAt != tt.subject.GraceEndsAt {
				t.Errorf("CachedStatus() = %+v, want state %d and the dates of %+v", status, tt.want, tt.subject)
			}
		})
	}
}

// Test_Service_ciSeat_grace pins that a CI seat is served through the same grace as a
// device, and still no longer than the token that proved the run.
func Test_Service_ciSeat_grace(t *testing.T) {
	//: Both variables, so the run is seen as CI whatever the environment says.
	t.Setenv(actionsTokenURLEnv, "https://pipelines.actions.githubusercontent.com/token")
	t.Setenv(actionsTokenBearerEnv, "runner-secret")

	now := time.Now().UTC().Truncate(time.Second)
	expired := now.Add(-time.Hour)
	tests := []struct {
		name      string
		graceEnds time.Time
		notAfter  time.Time
		wantErr   error
	}{
		{name: "the grace ends before the token", graceEnds: now.Add(time.Minute), notAfter: now.Add(time.Minute)},
		{name: "the token ends before the grace", graceEnds: now.Add(time.Hour), notAfter: now.Add(4 * time.Minute)},
		{name: "after the grace", graceEnds: now.Add(-time.Second), wantErr: coreent.ErrCINotEntitled},
		{name: "no grace", wantErr: coreent.ErrCINotEntitled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			world := newSeatWorld(t)
			token := world.mint(t, now.Add(-time.Minute), now.Add(4*time.Minute), "42", testProduct.CIAudience)
			roster := &coreent.RosterValue{
				IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(10 * time.Hour),
				CIAccounts: map[string]coreent.CIEntitlementValue{"42": {ExpiresAt: expired, GraceEndsAt: tt.graceEnds}},
			}
			answer := func(body string) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			}
			svc := NewServiceWithGetter(stubGet(func(string) (*http.Response, error) { return answer(string(world.jwks)) }), stubIdentity{}, nil, &testProduct).
				WithBearerFetch(func(string, string) (*http.Response, error) { return answer(`{"value":"` + token + `"}`) })
			grant, err := svc.ciSeat(roster, now)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("ciSeat() error = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				return
			}
			if grant.State != coreent.TermInGrace || !grant.GraceEndsAt.Equal(tt.graceEnds) || !grant.NotAfter.Equal(tt.notAfter) {
				t.Errorf("ciSeat() = %+v, want a seat in grace until %v", grant, tt.notAfter)
			}
		})
	}
}

// TestVerify_GraceUnreadable pins that the grace is read as strictly as the term beside
// it: a roster that spells it wrong is no roster.
func TestVerify_GraceUnreadable(t *testing.T) {
	outsideCI(t)
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	vendor := newKey('v')
	subjects, err := json.Marshal(map[string]map[string]any{sampleSubject: {
		"fp": replayFingerprint, "exp": now.Add(time.Hour), "grace": "a week",
	}})
	if err != nil {
		t.Fatalf("marshalling the subjects: %v", err)
	}
	served := signedRosterWith(t, vendor, replaySeatedRoster(now.Add(-time.Minute), nil, false), "subjects", string(subjects))
	svc := NewServiceWithGetter(stubRoundTripper{bundle: served},
		stubIdentity{subject: sampleSubject, fingerprint: replayFingerprint}, vendor.Public().(ed25519.PublicKey), &testProduct)
	if _, err := svc.Verify(now); !errors.Is(err, coreent.ErrRosterUnreachable) {
		t.Errorf("Verify() error = %v, want %v", err, coreent.ErrRosterUnreachable)
	}
}
