// Internal tests: a verifier that asks an access point before it reads a roster.
package entitlement

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
)

const (
	// pointAddress is where the test's access point is.
	pointAddress string = "https://licence.example/api/v1"
	// pointAudience is what a machine signs for there, written and not derived.
	pointAudience string = "https://licence.example"
	// pointChallenge is the challenge it gives.
	pointChallenge string = "Y2hhbGxlbmdl"
	// pointInstallation is the installation the machine names.
	pointInstallation string = "installation-1"
)

// errNoNetwork is an access point nobody can reach.
var errNoNetwork = errors.New("no route to host")

// signingIdentity is an Identity that also signs for an access point.
type signingIdentity struct {
	// recordingIdentity is the key as the roster knows it.
	*recordingIdentity
	// key signs the messages.
	key ed25519.PrivateKey
	// signErr is what signing fails with.
	signErr error
	// signed counts the signatures.
	signed int
}

// SignMessage signs with the case's key, or fails as the case says.
func (s *signingIdentity) SignMessage(_ string, message []byte) (public, signature []byte, err error) {
	s.signed++
	//: The case decides whether the key signs.
	if s.signErr != nil {
		return nil, nil, s.signErr
	}
	return s.key.Public().(ed25519.PublicKey), ed25519.Sign(s.key, message), nil
}

// _ asserts the double is an Identity and offers the sibling.
var (
	_ coreent.Identity      = (*signingIdentity)(nil)
	_ coreent.MessageSigner = (*signingIdentity)(nil)
)

// accessPoint is a service that answers one machine.
type accessPoint struct {
	// key signs its answers.
	key ed25519.PrivateKey
	// answer is what it says; its challenge is filled when it is empty.
	answer endpointAnswer
	// challenge is what it gives, as the raw body of a 200.
	challenge string
	// status answers the grant when it is not zero, with no signature.
	status int
	// down makes every request fail.
	down bool
	// body replaces the grant's answer.
	body []byte
	// asked is every request, as method and URL.
	asked []string
	// proved is whether the last grant request carried a proof that verifies.
	proved bool
}

// fetch answers as the case says.
func (a *accessPoint) fetch(method, url string, body []byte) (*http.Response, error) {
	a.asked = append(a.asked, method+" "+url)
	if a.down {
		return nil, errNoNetwork
	}
	reply := func(status int, content []byte) (*http.Response, error) {
		return &http.Response{StatusCode: status, Body: io.NopCloser(bytes.NewReader(content))}, nil
	}
	if strings.HasSuffix(url, "/challenge") {
		return reply(http.StatusOK, []byte(a.challenge))
	}
	var sent grantRequest
	if json.Unmarshal(body, &sent) == nil && len(sent.PublicKey) == ed25519.PublicKeySize {
		//: Written out, so that the machine and this service do not share the code.
		message := "widget licence v1 device proof\n" + pointAudience + "\n" + pointChallenge + "\n" +
			sampleSubject + "\n" + sampleSubject + "\n" + pointInstallation + "\n"
		a.proved = sent.Challenge == pointChallenge && sent.DeviceID == sampleSubject && sent.SubjectID == sampleSubject &&
			sent.Installation == pointInstallation && ed25519.Verify(sent.PublicKey, []byte(message), sent.Signature)
	}
	if a.status != 0 {
		return reply(a.status, []byte(`{"error":"no"}`))
	}
	if a.body != nil {
		return reply(http.StatusOK, a.body)
	}
	return reply(http.StatusOK, sealAnswer(a.key, a.answer))
}

// sealAnswer signs an answer as an access point does.
func sealAnswer(key ed25519.PrivateKey, answer endpointAnswer) []byte {
	document, _ := json.Marshal(answer)
	return sealBytes(key, document)
}

// sealDocument signs a document spelled member by member.
func sealDocument(t *testing.T, key ed25519.PrivateKey, members map[string]json.RawMessage) []byte {
	t.Helper()
	document, err := json.Marshal(members)
	if err != nil {
		t.Fatalf("the document: %v", err)
	}
	return sealBytes(key, document)
}

// sealBytes signs the bytes of a document.
func sealBytes(key ed25519.PrivateKey, document []byte) []byte {
	message := append([]byte("widget licence v1 grant\n"), document...)
	sealed, _ := json.Marshal(map[string]any{"keyId": "k1", "grant": document, "signature": ed25519.Sign(key, message)})
	return sealed
}

// pointAnswer is an answer of the given status about sampleSubject, good for a day.
func pointAnswer(status string, issued time.Time) endpointAnswer {
	return endpointAnswer{
		Audience: pointAudience, Challenge: pointChallenge,
		Subject:   answerSubject{Kind: "device", ID: sampleSubject, Fingerprint: replayFingerprint},
		Status:    status,
		ExpiresAt: issued.Add(30 * 24 * time.Hour), IssuedAt: issued, ValidUntil: issued.Add(24 * time.Hour),
	}
}

// swappableGetter serves whatever the test last gave it, and counts.
type swappableGetter struct {
	// stubRoundTripper is the origin.
	stubRoundTripper
	// asked counts the requests.
	asked int
}

// Get serves the current bundle.
func (s *swappableGetter) Get(url string) (*http.Response, error) {
	s.asked++
	return s.stubRoundTripper.Get(url)
}

// bench is a verifier with both sources, each under the test's hand.
type bench struct {
	service  *Service
	point    *accessPoint
	origin   *swappableGetter
	identity *signingIdentity
	vendor   ed25519.PrivateKey
}

// newKey is an ed25519 key that is always the same for a letter.
func newKey(letter byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{letter}, ed25519.SeedSize))
}

// newBench is a machine both sources entitle at now, with no cache.
func newBench(t *testing.T, now time.Time) *bench {
	t.Helper()
	b := &bench{
		point: &accessPoint{
			key: newKey('p'), answer: pointAnswer("active", now),
			challenge: `{"challenge":"` + pointChallenge + `","expiresInSeconds":60}`,
		},
		origin:   &swappableGetter{},
		identity: &signingIdentity{recordingIdentity: &recordingIdentity{subject: sampleSubject, fingerprint: replayFingerprint}, key: newKey('d')},
		vendor:   newKey('v'),
	}
	b.publish(t, now.Add(-time.Minute), true)
	b.service = b.verifier()
	return b
}

// verifier is another process of the same machine.
func (b *bench) verifier() *Service {
	return NewServiceWithGetter(b.origin, b.identity, b.vendor.Public().(ed25519.PublicKey), &testProduct).
		WithEndpoint(b.endpoint())
}

// endpoint names the test's access point.
func (b *bench) endpoint() EndpointValue {
	return EndpointValue{
		Address: pointAddress, Keys: [][]byte{b.point.key.Public().(ed25519.PublicKey)},
		Installation: pointInstallation, Fetch: b.point.fetch,
	}
}

// publish has the origin serve a roster signed at issued, with or without the subject.
func (b *bench) publish(t *testing.T, issued time.Time, seated bool) {
	t.Helper()
	roster := replaySeatedRoster(issued, nil, false)
	if !seated {
		roster.Subjects = map[string]coreent.SubjectValue{}
	}
	b.origin.bundle = signedBundle(t, b.vendor, roster)
}

// outsideCI keeps Verify off the CI path. It sets the environment, so its caller is
// sequential.
func outsideCI(t *testing.T) {
	t.Helper()
	t.Setenv(actionsTokenURLEnv, "")
	t.Setenv(actionsTokenBearerEnv, "")
}

// TestService_GrantEndpointPreferred pins that a signed answer decides before the
// roster, whichever way it goes.
func TestService_GrantEndpointPreferred(t *testing.T) {
	outsideCI(t)
	now := time.Now().UTC().Truncate(time.Second)

	tests := []struct {
		name   string
		status string
		// seated is whether the roster lists the machine.
		seated bool
		// noRoster is an origin that answers nothing.
		noRoster bool
		want     error
	}{
		{name: "active, and the roster agrees", status: "active", seated: true},
		{name: "active, and the roster does not list it", status: "active"},
		{name: "active, and no roster", status: "active", noRoster: true},
		{name: "revoked, and the roster lists it", status: "revoked", seated: true, want: coreent.ErrRevoked},
		{name: "expired, and the roster lists it", status: "expired", seated: true, want: coreent.ErrLicenseExpired},
		{name: "revoked, and no roster", status: "revoked", noRoster: true, want: coreent.ErrRevoked},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newBench(t, now)
			b.publish(t, now.Add(-time.Minute), tt.seated)
			b.origin.fail = tt.noRoster
			b.point.answer = pointAnswer(tt.status, now)

			grant, err := b.service.Verify(now)
			if !errors.Is(err, tt.want) {
				t.Fatalf("Verify() error = %v, want %v", err, tt.want)
			}
			if !b.point.proved {
				t.Error("the access point could not check the machine's proof")
			}
			want := []string{"GET " + pointAddress + "/challenge", "POST " + pointAddress + "/grant"}
			if strings.Join(b.point.asked, ",") != strings.Join(want, ",") {
				t.Errorf("requests = %q, want %q", b.point.asked, want)
			}
			if tt.want != nil {
				if grant != (coreent.GrantValue{}) {
					t.Errorf("grant = %+v beside a refusal, want none", grant)
				}
				return
			}
			//: The roster's own window is ten hours: a day shows whose grant it is.
			if !grant.Endpoint || grant.Offline || !grant.NotAfter.Equal(now.Add(24*time.Hour)) {
				t.Errorf("grant = %+v, want the access point's, for a day", grant)
			}
			if b.identity.unbound != 1 {
				t.Errorf("proofs of possession = %d, want 1", b.identity.unbound)
			}
		})
	}
}

// TestService_GrantEndpointTerm pins that the license's own end bounds the grant.
func TestService_GrantEndpointTerm(t *testing.T) {
	outsideCI(t)
	now := time.Now().UTC().Truncate(time.Second)
	b := newBench(t, now)
	b.point.answer.ExpiresAt = now.Add(time.Hour)
	grant, err := b.service.Verify(now)
	if err != nil || !grant.NotAfter.Equal(now.Add(time.Hour)) {
		t.Errorf("Verify() = %+v, %v, want a grant that ends with the license", grant, err)
	}
}

// TestService_GrantEndpointTampered pins that no byte of an answer can be changed: the
// verdict is the access point's, or it is the roster's.
func TestService_GrantEndpointTampered(t *testing.T) {
	outsideCI(t)
	now := time.Now().UTC().Truncate(time.Second)
	b := newBench(t, now)
	var envelope struct {
		Grant     []byte `json:"grant"`
		Signature []byte `json:"signature"`
	}
	if err := json.Unmarshal(sealAnswer(b.point.key, b.point.answer), &envelope); err != nil {
		t.Fatalf("reading the answer: %v", err)
	}
	//: The roster does not list the machine, so a grant is the access point's.
	b.publish(t, now.Add(-time.Minute), false)

	try := func(part string, target []byte) {
		for i := range target {
			target[i] ^= 1
			b.point.body, _ = json.Marshal(envelope)
			if _, err := b.service.Verify(now); !errors.Is(err, coreent.ErrRevoked) {
				t.Errorf("byte %d of the %s changed: error = %v, want the roster's %v", i, part, err, coreent.ErrRevoked)
			}
			target[i] ^= 1
		}
	}
	try("grant", envelope.Grant)
	try("signature", envelope.Signature)

	//: The control: untouched, the same bytes entitle.
	b.point.body, _ = json.Marshal(envelope)
	if grant, err := b.service.Verify(now); err != nil || !grant.Endpoint {
		t.Errorf("Verify() of the untouched answer = %+v, %v, want the access point's grant", grant, err)
	}
}

// TestService_GrantEndpointUndecided pins every answer that says nothing of this
// machine: the roster decides, both ways, and the reason is kept for whoever reads.
func TestService_GrantEndpointUndecided(t *testing.T) {
	outsideCI(t)
	now := time.Now().UTC().Truncate(time.Second)

	// changed is a genuine signature over an answer that is not right.
	changed := func(change func(*endpointAnswer)) func(*bench) {
		return func(b *bench) { change(&b.point.answer) }
	}
	tests := []struct {
		name  string
		apply func(b *bench)
		// says is in the fields of the refusal when there is no roster either.
		says string
	}{
		{name: "no network", apply: func(b *bench) { b.point.down = true }, says: "no route to host"},
		{name: "a 401", apply: func(b *bench) { b.point.status = http.StatusUnauthorized }, says: "status=401"},
		{name: "a 403", apply: func(b *bench) { b.point.status = http.StatusForbidden }, says: "status=403"},
		{name: "a 429", apply: func(b *bench) { b.point.status = http.StatusTooManyRequests }, says: "status=429"},
		{name: "a 503", apply: func(b *bench) { b.point.status = http.StatusServiceUnavailable }, says: "status=503"},
		{name: "a proxy's page", apply: func(b *bench) { b.point.body = []byte("<html>sign in</html>") }, says: "not an envelope"},
		{name: "a proxy's page as a challenge", apply: func(b *bench) { b.point.challenge = "<html>" }, says: "no challenge"},
		{name: "an empty challenge", apply: func(b *bench) { b.point.challenge = `{}` }, says: "no challenge"},
		{name: "a challenge of two lines", apply: func(b *bench) { b.point.challenge = `{"challenge":"a\nb"}` }, says: "no challenge"},
		{name: "a challenge past the bound", apply: func(b *bench) { b.point.challenge = `{"challenge":"` + strings.Repeat("a", 513) + `"}` }, says: "no challenge"},
		{name: "an answer past the cap", apply: func(b *bench) { b.point.body = bytes.Repeat([]byte(" "), 64<<10+1) }, says: "past the cap"},
		{name: "another signer", apply: func(b *bench) { b.point.key = newKey('x') }, says: "no key of the access point"},
		{name: "a member twice", apply: func(b *bench) { b.point.body = []byte(`{"grant":"","grant":"","signature":""}`) }, says: "named twice"},
		{name: "another audience", apply: changed(func(a *endpointAnswer) { a.Audience = "https://other.example" }), says: "somebody else"},
		{name: "another machine", apply: changed(func(a *endpointAnswer) { a.Subject.ID = "other" }), says: "somebody else"},
		{name: "another kind of subject", apply: changed(func(a *endpointAnswer) { a.Subject.Kind = "job" }), says: "somebody else"},
		{name: "another challenge", apply: changed(func(a *endpointAnswer) { a.Challenge = "b2xk" }), says: "another challenge"},
		{name: "another key", apply: changed(func(a *endpointAnswer) { a.Subject.Fingerprint = "SHA256:other" }), says: "another key"},
		{name: "no key named", apply: changed(func(a *endpointAnswer) { a.Subject.Fingerprint = "" }), says: "another key"},
		{name: "more than a day", apply: changed(func(a *endpointAnswer) { a.ValidUntil = a.IssuedAt.Add(24*time.Hour + time.Second) }), says: "window"},
		{name: "an end before its start", apply: changed(func(a *endpointAnswer) { a.ValidUntil = a.IssuedAt.Add(-time.Second) }), says: "window"},
		{name: "no instant", apply: changed(func(a *endpointAnswer) { a.IssuedAt, a.ValidUntil = time.Time{}, time.Time{} }), says: "window"},
		{name: "over by the local clock", apply: changed(func(a *endpointAnswer) { a.ValidUntil = a.IssuedAt }), says: "over by the local clock"},
		{name: "a status of a later version", apply: changed(func(a *endpointAnswer) { a.Status = "paused" }), says: "does not know"},
		{name: "a key that does not sign", apply: func(b *bench) { b.identity.signErr = coreent.ErrNoPossession }, says: "endpoint"},
		{name: "an address in clear", apply: func(b *bench) {
			endpoint := b.endpoint()
			endpoint.Address = "http://licence.example"
			b.service.WithEndpoint(endpoint)
		}, says: "misconfigured"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			listed := newBench(t, now)
			tt.apply(listed)
			//: The roster lists the machine.
			if grant, err := listed.service.Verify(now); err != nil || grant.Endpoint || !grant.NotAfter.Equal(now.Add(10*time.Hour-time.Minute)) {
				t.Errorf("Verify() = %+v, %v, want the roster's grant", grant, err)
			}

			dropped := newBench(t, now)
			dropped.publish(t, now.Add(-time.Minute), false)
			tt.apply(dropped)
			//: The roster does not.
			if _, err := dropped.service.Verify(now); !errors.Is(err, coreent.ErrRevoked) {
				t.Errorf("Verify() error = %v, want the roster's %v", err, coreent.ErrRevoked)
			}

			alone := newBench(t, now)
			alone.origin.fail = true
			tt.apply(alone)
			//: There is none: today's error, and why the access point did not help.
			_, err := alone.service.Verify(now)
			if !errors.Is(err, coreent.ErrRosterUnreachable) || !strings.Contains(diagnose(err), tt.says) {
				t.Errorf("Verify() error = %v (%s), want %v saying %q", err, diagnose(err), coreent.ErrRosterUnreachable, tt.says)
			}
		})
	}
}

// TestService_GrantEndpointFallback pins the order when the access point is cut off: the
// last answer it signed while it is good, then the roster, and never past a day.
func TestService_GrantEndpointFallback(t *testing.T) {
	outsideCI(t)
	now := time.Now().UTC().Truncate(time.Second)

	tests := []struct {
		name   string
		status string
		// after is when the machine verifies again, with the access point cut off.
		after time.Duration
		// roster is when the roster it then reads was signed, from now; seated says
		// whether it lists the machine, and none that there is no roster.
		roster time.Duration
		seated bool
		none   bool
		// kept is whether the last answer decides, and want the refusal.
		kept bool
		want error
	}{
		{name: "active, and no roster", status: "active", after: 23 * time.Hour, none: true, kept: true},
		{name: "active, on the last second of its day", status: "active", after: 24*time.Hour - time.Second, none: true, kept: true},
		{name: "active, a day later, and no roster", status: "active", after: 24 * time.Hour, none: true, want: coreent.ErrRosterUnreachable},
		{name: "active, a day later, and a roster", status: "active", after: 24 * time.Hour, roster: 23 * time.Hour, seated: true},
		{name: "active, and an older roster without it", status: "active", after: time.Hour, roster: -time.Second, kept: true},
		{name: "active, and a roster without it at the same instant", status: "active", after: time.Hour, want: coreent.ErrRevoked},
		{name: "active, and a later roster without it", status: "active", after: time.Hour, roster: time.Minute, want: coreent.ErrRevoked},
		{name: "active, and a later roster with it", status: "active", after: time.Hour, roster: time.Minute, seated: true, kept: true},
		{name: "revoked, and no roster", status: "revoked", after: time.Hour, none: true, kept: true, want: coreent.ErrRevoked},
		{name: "revoked, and an older roster with it", status: "revoked", after: time.Hour, roster: -time.Second, seated: true, kept: true, want: coreent.ErrRevoked},
		{name: "revoked, and a roster with it at the same instant", status: "revoked", after: time.Hour, seated: true, kept: true, want: coreent.ErrRevoked},
		{name: "revoked, and a later roster with it", status: "revoked", after: time.Hour, roster: time.Second, seated: true},
		{name: "revoked, and a later roster without it", status: "revoked", after: time.Hour, roster: time.Second, want: coreent.ErrRevoked},
		{name: "expired, and a later roster with it", status: "expired", after: time.Hour, roster: time.Second, seated: true},
		{name: "expired, and a later roster without it", status: "expired", after: time.Hour, roster: time.Second, want: coreent.ErrLicenseExpired},
		{name: "revoked, days later, and no roster", status: "revoked", after: 72 * time.Hour, none: true, kept: true, want: coreent.ErrRevoked},
		{name: "expired, and an older roster with it", status: "expired", after: time.Hour, roster: -time.Second, seated: true, kept: true, want: coreent.ErrLicenseExpired},
	}
	for _, tt := range tests {
		//: By the process's memory, then by the cache another process reads.
		for _, cached := range []bool{false, true} {
			name := tt.name + ", in one process"
			if cached {
				name = tt.name + ", by the cache"
			}
			t.Run(name, func(t *testing.T) {
				b := newBench(t, now)
				b.origin.fail = true
				b.point.answer = pointAnswer(tt.status, now)
				dir := ""
				if cached {
					dir = t.TempDir()
				}
				b.service.WithCache(dir)
				_, _ = b.service.Verify(now)

				b.point.down = true
				b.origin.fail = tt.none
				b.publish(t, now.Add(tt.roster), tt.seated)
				if cached {
					b.service = b.verifier().WithCache(dir)
				}
				grant, err := b.service.Verify(now.Add(tt.after))
				if !errors.Is(err, tt.want) {
					t.Fatalf("Verify() error = %v, want %v", err, tt.want)
				}
				if tt.want != nil {
					return
				}
				if grant.Endpoint != tt.kept || grant.Offline != tt.kept {
					t.Errorf("grant = %+v, want the kept answer = %v", grant, tt.kept)
				}
				if tt.kept && grant.NotAfter.After(now.Add(24*time.Hour)) {
					t.Errorf("grant ends at %v, past a day after the answer", grant.NotAfter)
				}
			})
		}
	}
}

// TestService_GrantEndpointFreshOverRoster pins that a fresh yes holds over a roster
// signed after it that no longer lists the machine: a license is taken back at the
// access point.
func TestService_GrantEndpointFreshOverRoster(t *testing.T) {
	outsideCI(t)
	now := time.Now().UTC().Truncate(time.Second)
	b := newBench(t, now)
	b.publish(t, now.Add(time.Minute), false)
	if grant, err := b.service.Verify(now.Add(2 * time.Minute)); err != nil || !grant.Endpoint || grant.Offline {
		t.Errorf("Verify() = %+v, %v, want the access point's fresh grant", grant, err)
	}
}

// TestService_GrantEndpointRefusalLifted pins that a yes of the access point replaces the
// refusal kept before it, for the next verification that cannot ask.
func TestService_GrantEndpointRefusalLifted(t *testing.T) {
	outsideCI(t)
	now := time.Now().UTC().Truncate(time.Second)
	b := newBench(t, now)
	b.point.answer = pointAnswer("revoked", now)
	if _, err := b.service.Verify(now); !errors.Is(err, coreent.ErrRevoked) {
		t.Fatalf("Verify() error = %v, want %v", err, coreent.ErrRevoked)
	}
	b.point.answer = pointAnswer("active", now.Add(time.Minute))
	if _, err := b.service.Verify(now.Add(time.Minute)); err != nil {
		t.Fatalf("Verify() error = %v, want nil", err)
	}
	b.point.down = true
	if grant, err := b.service.Verify(now.Add(time.Hour)); err != nil || !grant.Endpoint || !grant.Offline {
		t.Errorf("Verify() = %+v, %v, want the last answer's grant", grant, err)
	}
}

// TestService_GrantEndpointTransportGone pins that a transport which ends its goroutine
// instead of returning is an access point that did not answer: the roster decides.
func TestService_GrantEndpointTransportGone(t *testing.T) {
	outsideCI(t)
	now := time.Now().UTC().Truncate(time.Second)
	b := newBench(t, now)
	endpoint := b.endpoint()
	endpoint.Fetch = func(string, string, []byte) (*http.Response, error) {
		runtime.Goexit()
		return nil, nil
	}
	if grant, err := b.service.WithEndpoint(endpoint).Verify(now); err != nil || grant.Endpoint {
		t.Errorf("Verify() = %+v, %v, want the roster's grant", grant, err)
	}
}

// slowGetter is an origin that takes its time.
type slowGetter struct {
	// Getter answers in the end.
	Getter
	// wait is how long it takes.
	wait time.Duration
}

// Get waits, then answers.
func (s slowGetter) Get(url string) (*http.Response, error) {
	time.Sleep(s.wait)
	return s.Getter.Get(url)
}

// TestService_GrantEndpointSlow pins how long a verification takes: the slower of the
// access point and the roster, and never their sum. The clock is a simulated one.
func TestService_GrantEndpointSlow(t *testing.T) {
	outsideCI(t)

	tests := []struct {
		name string
		// point is the time of each of the two requests, and down an access point that
		// never answers; roster is the origin's time, and lost one that never answers.
		point  time.Duration
		down   bool
		roster time.Duration
		lost   bool
		want   time.Duration
	}{
		{name: "both quick", point: 100 * time.Millisecond, roster: 200 * time.Millisecond, want: 200 * time.Millisecond},
		{name: "a slow roster", point: 100 * time.Millisecond, roster: fetchTimeout, want: fetchTimeout},
		{name: "a roster that never comes", point: 100 * time.Millisecond, roster: fetchTimeout, lost: true, want: fetchTimeout},
		{name: "an access point that never answers", point: fetchTimeout, down: true, roster: 200 * time.Millisecond, want: fetchTimeout},
		{name: "neither answers", point: fetchTimeout, down: true, roster: fetchTimeout, lost: true, want: fetchTimeout},
		{name: "an access point at the edge of its bound twice", point: fetchTimeout, roster: 200 * time.Millisecond, want: 2 * fetchTimeout},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				now := time.Now().UTC().Truncate(time.Second)
				b := newBench(t, now)
				b.point.down, b.origin.fail = tt.down, tt.lost
				endpoint := b.endpoint()
				endpoint.Fetch = func(method, url string, body []byte) (*http.Response, error) {
					time.Sleep(tt.point)
					return b.point.fetch(method, url, body)
				}
				b.service.client = slowGetter{Getter: b.origin, wait: tt.roster}
				b.service.WithEndpoint(endpoint)
				start := time.Now()
				_, _ = b.service.Verify(now)
				if took := time.Since(start); took != tt.want {
					t.Errorf("Verify() took %v, want %v", took, tt.want)
				}
			})
		})
	}
}

// TestService_GrantEndpointKeptElsewhere pins that a cache is worth nothing to a
// machine that does not hold the key, nor once a byte of it moved.
func TestService_GrantEndpointKeptElsewhere(t *testing.T) {
	outsideCI(t)
	now := time.Now().UTC().Truncate(time.Second)

	tests := []struct {
		name  string
		apply func(t *testing.T, b *bench, dir string)
		clock time.Duration
	}{
		{name: "another key", apply: func(_ *testing.T, b *bench, _ string) { b.identity.fingerprint = "SHA256:other" }},
		{name: "another subject", apply: func(_ *testing.T, b *bench, _ string) { b.identity.subject = "other" }},
		{name: "a byte changed", apply: func(t *testing.T, _ *bench, dir string) {
			t.Helper()
			path := filepath.Join(dir, keptAnswerName(sampleSubject))
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("reading the kept answer: %v", err)
			}
			if err := os.WriteFile(path, bytes.Replace(raw, []byte(`"grant":"e`), []byte(`"grant":"f`), 1), 0o600); err != nil {
				t.Fatalf("changing the kept answer: %v", err)
			}
		}},
		{name: "a clock before the answer", apply: func(*testing.T, *bench, string) {}, clock: -time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newBench(t, now)
			b.origin.fail = true
			dir := t.TempDir()
			b.service.WithCache(dir)
			if _, err := b.service.Verify(now); err != nil {
				t.Fatalf("Verify() error = %v, want nil", err)
			}
			b.point.down = true
			//: The control: nothing changed, and the cache serves.
			if _, err := b.verifier().WithCache(dir).Verify(now); err != nil {
				t.Fatalf("Verify() by the cache: error = %v, want nil", err)
			}
			tt.apply(t, b, dir)
			if grant, err := b.verifier().WithCache(dir).Verify(now.Add(tt.clock)); err == nil {
				t.Errorf("Verify() = %+v, want a refusal", grant)
			}
		})
	}
}

// TestService_GrantEndpointTwoSubjects pins that two identities which share a cache, or
// a verifier, do not share their answers: a yes to the second leaves the refusal of the
// first.
func TestService_GrantEndpointTwoSubjects(t *testing.T) {
	outsideCI(t)
	now := time.Now().UTC().Truncate(time.Second)
	const second string = "88888888-aaaa-4aaa-8aaa-aaaaaaaaaaaa"

	for _, cached := range []bool{false, true} {
		name := "one process"
		if cached {
			name = "one cache"
		}
		t.Run(name, func(t *testing.T) {
			b := newBench(t, now)
			next := func() *Service { return b.service }
			if cached {
				dir := t.TempDir()
				next = func() *Service { return b.verifier().WithCache(dir) }
			}
			b.point.answer = pointAnswer("revoked", now)
			if _, err := next().Verify(now); !errors.Is(err, coreent.ErrRevoked) {
				t.Fatalf("Verify() of the first: error = %v, want %v", err, coreent.ErrRevoked)
			}
			b.identity.subject = second
			b.point.answer = pointAnswer("active", now.Add(time.Second))
			b.point.answer.Subject.ID = second
			if _, err := next().Verify(now.Add(time.Second)); err != nil {
				t.Fatalf("Verify() of the second: error = %v, want nil", err)
			}
			b.identity.subject = sampleSubject
			b.point.down = true
			if grant, err := next().Verify(now.Add(time.Hour)); !errors.Is(err, coreent.ErrRevoked) {
				t.Errorf("Verify() of the first, cut off = %+v, %v, want %v", grant, err, coreent.ErrRevoked)
			}
		})
	}
}

// TestService_GrantEndpointSignerGone pins that an identity which stopped signing asks
// nothing more and is still held to the last answer; only the option taken out ends it.
func TestService_GrantEndpointSignerGone(t *testing.T) {
	outsideCI(t)
	now := time.Now().UTC().Truncate(time.Second)
	b := newBench(t, now)
	b.point.answer = pointAnswer("revoked", now)
	if _, err := b.service.Verify(now); !errors.Is(err, coreent.ErrRevoked) {
		t.Fatalf("Verify() error = %v, want %v", err, coreent.ErrRevoked)
	}
	asked := len(b.point.asked)
	b.service.identity = b.identity.recordingIdentity
	if _, err := b.service.Verify(now); !errors.Is(err, coreent.ErrRevoked) || len(b.point.asked) != asked {
		t.Errorf("Verify() without a signer: error = %v and %d requests more, want %v and none", err, len(b.point.asked)-asked, coreent.ErrRevoked)
	}
	if grant, err := b.service.WithEndpoint(EndpointValue{}).Verify(now); err != nil || grant.Endpoint {
		t.Errorf("Verify() without the option = %+v, %v, want the roster's grant", grant, err)
	}
}

// TestService_GrantEndpointAbsent pins that a verifier without an access point is the one
// it was: no request more, and the same answers.
func TestService_GrantEndpointAbsent(t *testing.T) {
	outsideCI(t)
	now := time.Now().UTC().Truncate(time.Second)

	tests := []struct {
		name  string
		apply func(b *bench)
	}{
		{name: "the zero value", apply: func(b *bench) { b.service.WithEndpoint(EndpointValue{}) }},
		{name: "an identity that does not sign", apply: func(b *bench) { b.service.identity = b.identity.recordingIdentity }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newBench(t, now)
			tt.apply(b)
			plain := &swappableGetter{stubRoundTripper: b.origin.stubRoundTripper}
			want, _ := NewServiceWithGetter(plain, b.identity.recordingIdentity, b.vendor.Public().(ed25519.PublicKey), &testProduct).Verify(now)
			grant, err := b.service.Verify(now)
			if err != nil || grant != want {
				t.Errorf("Verify() = %+v, %v, want %+v", grant, err, want)
			}
			if len(b.point.asked) != 0 || b.identity.signed != 0 || b.origin.asked != plain.asked {
				t.Errorf("requests = %d and %q, signatures = %d, want %d roster requests alone", b.origin.asked, b.point.asked, b.identity.signed, plain.asked)
			}
		})
	}

	//: Its errors are untouched as well: they do not mention an access point.
	b := newBench(t, now)
	b.origin.fail = true
	if _, err := b.service.WithEndpoint(EndpointValue{}).Verify(now); err == nil || strings.Contains(diagnose(err), "endpoint") {
		t.Errorf("Verify() error = %s, want the roster's alone", diagnose(err))
	}
}

// TestService_GrantEndpointSpacedChallenge pins that a challenge may hold spaces.
func TestService_GrantEndpointSpacedChallenge(t *testing.T) {
	outsideCI(t)
	now := time.Now().UTC().Truncate(time.Second)
	b := newBench(t, now)
	b.point.challenge = `{"challenge":"a challenge"}`
	b.point.answer.Challenge = "a challenge"
	if grant, err := b.service.Verify(now); err != nil || !grant.Endpoint {
		t.Errorf("Verify() = %+v, %v, want the access point's grant", grant, err)
	}
}

// TestService_GrantEndpointInCI pins that a CI run is the roster's to decide.
func TestService_GrantEndpointInCI(t *testing.T) {
	t.Setenv(actionsTokenURLEnv, "https://127.0.0.1:1/token")
	t.Setenv(actionsTokenBearerEnv, "bearer")
	now := time.Now().UTC().Truncate(time.Second)
	b := newBench(t, now)
	_, _ = b.service.Verify(now)
	if len(b.point.asked) != 0 {
		t.Errorf("requests = %q in a CI run, want none", b.point.asked)
	}
}

// TestService_GrantEndpointNoFingerprint pins that two absent names are not a match: an
// answer that names no key entitles nobody.
func TestService_GrantEndpointNoFingerprint(t *testing.T) {
	outsideCI(t)
	now := time.Now().UTC().Truncate(time.Second)
	b := newBench(t, now)
	b.origin.fail = true
	b.point.answer.Subject.Fingerprint = ""
	b.identity.fingerprint = ""
	if grant, err := b.service.Verify(now); !errors.Is(err, coreent.ErrRosterUnreachable) {
		t.Errorf("Verify() = %+v, %v, want %v", grant, err, coreent.ErrRosterUnreachable)
	}
}

// TestService_GrantEndpointFloor pins that the mandatory version is the roster's, and
// holds over an answer of the access point.
func TestService_GrantEndpointFloor(t *testing.T) {
	outsideCI(t)
	now := time.Now().UTC().Truncate(time.Second)
	b := newBench(t, now)
	roster := replaySeatedRoster(now.Add(-time.Minute), nil, false)
	roster.RequiredVersion = "2.0.0"
	b.origin.bundle = signedBundle(t, b.vendor, roster)
	_, err := b.service.WithVersion("1.0.0").Verify(now)
	if !errors.Is(err, coreent.ErrUpdateRequired) {
		t.Errorf("Verify() error = %v, want %v", err, coreent.ErrUpdateRequired)
	}
}

// TestService_GrantEndpointReportID: the identifier an access point gives a license comes
// with every grant that rests on its answer, given now or kept, and with nothing else.
// One that cannot be read counts as none, and the answer still decides.
func TestService_GrantEndpointReportID(t *testing.T) {
	outsideCI(t)
	const given = `"R3PORT"`
	longest := strings.Repeat("r", 128)
	now := time.Now().Truncate(time.Second)
	tests := []struct {
		name string
		// member is the JSON value of reportId, or empty for an answer without it.
		member string
		status string
		// silent has the access point answer nothing from the start.
		silent bool
		// unset leaves the verifier without an access point.
		unset bool
		// graced has the term over, and served through the grace signed with it.
		graced bool
		// floor is the version the roster asks for.
		floor string
		want  string
		err   error
	}{
		{name: "a text", member: given, want: "R3PORT"},
		{name: "every character it may hold", member: `"aZ09._-"`, want: "aZ09._-"},
		{name: "a digit first", member: `"3R"`, want: "3R"},
		{name: "a hyphen first", member: `"-R3"`},
		{name: "a dot first", member: `".R3"`},
		{name: "an underscore first", member: `"_R3"`},
		{name: "with a slash", member: `"R3/PORT"`},
		{name: "with a quote", member: `"R3\"PORT"`},
		{name: "the longest one", member: `"` + longest + `"`, want: longest},
		{name: "beside the version floor", member: given, floor: "2.0.0", want: "R3PORT", err: coreent.ErrUpdateRequired},
		{name: "a term in its grace", member: given, graced: true, want: "R3PORT"},
		{name: "an access point that gives none"},
		{name: "a number", member: `42`},
		{name: "an object", member: `{"id":"R3PORT"}`},
		{name: "a list", member: `["R3PORT"]`},
		{name: "a boolean", member: `true`},
		{name: "null", member: `null`},
		{name: "an empty text", member: `""`},
		{name: "over the bound", member: `"` + longest + `r"`},
		{name: "with a space", member: `"R3 PORT"`},
		{name: "with a line feed", member: `"R3\nPORT"`},
		{name: "with a delete character", member: "\"R3\x7fPORT\""},
		{name: "outside ASCII", member: `"R3PORTé"`},
		{name: "the roster decides", member: given, silent: true},
		{name: "no access point", member: given, unset: true},
		{name: "a refusal", member: given, status: answerRevoked, err: coreent.ErrRevoked},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newBench(t, now)
			status := tt.status
			if status == "" {
				status = answerActive
			}
			answer := pointAnswer(status, now)
			state := coreent.TermActive
			if tt.graced {
				graceEnds, err := json.Marshal(now.Add(48 * time.Hour))
				if err != nil {
					t.Fatalf("the end of the grace: %v", err)
				}
				answer.ExpiresAt, answer.GraceEndsAt, state = now.Add(-time.Hour), graceEnds, coreent.TermInGrace
			}
			b.point.body = sealWithReportID(t, b.point.key, answer, tt.member)
			b.point.down = tt.silent
			roster := replaySeatedRoster(now.Add(-time.Minute), nil, false)
			roster.RequiredVersion = tt.floor
			b.origin.bundle = signedBundle(t, b.vendor, roster)
			v := b.verifier().WithVersion("1.0.0")
			if tt.unset {
				v.WithEndpoint(EndpointValue{})
			}
			//: Given now, then by the answer that was kept.
			for _, when := range []string{"now", "kept"} {
				grant, err := v.Verify(now)
				if !errors.Is(err, tt.err) {
					t.Fatalf("%s: Verify() = %v, want %v", when, err, tt.err)
				}
				if refusal, ok := errors.AsType[*UpdateRequiredError](err); ok && refusal.Grant != nil {
					grant = *refusal.Grant
				}
				decided := !tt.silent && !tt.unset
				if tt.err == nil && grant.Endpoint != decided {
					t.Errorf("%s: Verify() Endpoint = %v, want %v", when, grant.Endpoint, decided)
				}
				if tt.graced && grant.State != state {
					t.Errorf("%s: Verify() State = %v, want %v", when, grant.State, state)
				}
				if grant.ReportID != tt.want {
					t.Errorf("%s: Verify() ReportID = %q, want %q", when, grant.ReportID, tt.want)
				}
				b.point.down = true
			}
		})
	}
}

// sealWithReportID signs answer with member as the JSON value of its reportId, which
// the typed answer cannot spell, or without one for an empty member.
func sealWithReportID(t *testing.T, key ed25519.PrivateKey, answer endpointAnswer, member string) []byte {
	t.Helper()
	plain, plainErr := json.Marshal(answer)
	document := map[string]json.RawMessage{}
	if err := errors.Join(plainErr, json.Unmarshal(plain, &document)); err != nil {
		t.Fatalf("the answer: %v", err)
	}
	delete(document, "reportId")
	if member != "" {
		document["reportId"] = json.RawMessage(member)
	}
	return sealDocument(t, key, document)
}

// Test_endpoint_vectors pins the bytes both sides sign. An access point written
// elsewhere holds the same two digests.
func Test_endpoint_vectors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		message []byte
		want    string
	}{
		{
			name: "the machine's proof",
			message: proofMessage("example", "https://licence.example", pointChallenge,
				"11111111-1111-4111-8111-111111111111", pointInstallation),
			want: "bc012271d8cc215d3abd65a7675f2a90cddc71a77f3e8d76a7f75d3b9eec5569",
		},
		{
			name: "the machine's proof for an address with a port",
			message: proofMessage("example", "https://licence.example:8443", pointChallenge,
				"11111111-1111-4111-8111-111111111111", pointInstallation),
			want: "4f9ca2e5e49ad71b8aeb04fa94807a4a462c189323a803f504c60fed790e8771",
		},
		{
			name:    "the access point's answer",
			message: answerMessage("example", []byte(`{"status":"active"}`)),
			want:    "9174182538b20eb874e4753df1ec24f937eecb38e7c46496ee451f7247fe15cc",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			digest := sha256.Sum256(tt.message)
			if got := hex.EncodeToString(digest[:]); got != tt.want {
				t.Errorf("digest of %q = %s, want %s", tt.message, got, tt.want)
			}
		})
	}
}

// TestEndpointValue_Validate pins which access points can be asked.
func TestEndpointValue_Validate(t *testing.T) {
	t.Parallel()

	key := [][]byte{newKey('p').Public().(ed25519.PublicKey)}
	tests := []struct {
		name     string
		endpoint *EndpointValue
		wantErr  bool
	}{
		{name: "a host", endpoint: &EndpointValue{Address: "https://licence.example", Keys: key}},
		{name: "a port and a path", endpoint: &EndpointValue{Address: "https://licence.example:8443/api/v1", Keys: key, Installation: pointInstallation}},
		{name: "nil", wantErr: true},
		{name: "zero", endpoint: &EndpointValue{}, wantErr: true},
		{name: "spaces in the installation", endpoint: &EndpointValue{Address: pointAddress, Keys: key, Installation: "Laptop A"}},
		{name: "a tab in the installation", endpoint: &EndpointValue{Address: pointAddress, Keys: key, Installation: "a\tb"}, wantErr: true},
		{name: "a delete in the installation", endpoint: &EndpointValue{Address: pointAddress, Keys: key, Installation: "a\x7fb"}, wantErr: true},
		{name: "an empty key", endpoint: &EndpointValue{Address: pointAddress, Keys: [][]byte{nil}}, wantErr: true},
		{name: "a key of another size", endpoint: &EndpointValue{Address: pointAddress, Keys: [][]byte{make([]byte, 31), make([]byte, 33)}}, wantErr: true},
		{name: "a usable key beside an empty one", endpoint: &EndpointValue{Address: pointAddress, Keys: [][]byte{nil, key[0]}}},
		{name: "a usable key past the ones kept", endpoint: &EndpointValue{Address: pointAddress, Keys: [][]byte{nil, nil, nil, nil, key[0]}}, wantErr: true},
		{name: "a space in the host", endpoint: &EndpointValue{Address: "https://licence%20a.example", Keys: key}, wantErr: true},
		{name: "no key", endpoint: &EndpointValue{Address: pointAddress}, wantErr: true},
		{name: "http", endpoint: &EndpointValue{Address: "http://licence.example", Keys: key}, wantErr: true},
		{name: "no host", endpoint: &EndpointValue{Address: "https:///api", Keys: key}, wantErr: true},
		{name: "a name outside ASCII", endpoint: &EndpointValue{Address: "https://licenc\u00e9.example", Keys: key}, wantErr: true},
		{name: "an empty query", endpoint: &EndpointValue{Address: "https://licence.example/a?", Keys: key}, wantErr: true},
		{name: "a query", endpoint: &EndpointValue{Address: "https://licence.example/a?b=c", Keys: key}, wantErr: true},
		{name: "a fragment", endpoint: &EndpointValue{Address: "https://licence.example/a#b", Keys: key}, wantErr: true},
		{name: "an account", endpoint: &EndpointValue{Address: "https://user@licence.example", Keys: key}, wantErr: true},
		{name: "an installation of two lines", endpoint: &EndpointValue{Address: pointAddress, Keys: key, Installation: "a\nb"}, wantErr: true},
		{name: "an installation past the bound", endpoint: &EndpointValue{Address: pointAddress, Keys: key, Installation: strings.Repeat("a", 65)}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if err := tt.endpoint.Validate(); (err != nil) != tt.wantErr {
				t.Errorf("Validate() = %v, want an error = %v", err, tt.wantErr)
			}
		})
	}
}

// TestEndpointValue_location pins the one spelling of an address: what is signed, and
// what is asked.
func TestEndpointValue_location(t *testing.T) {
	t.Parallel()

	tests := []struct {
		address, audience, base string
	}{
		{address: "https://licence.example", audience: "https://licence.example", base: "https://licence.example"},
		{address: "HTTPS://Licence.Example:443/", audience: "https://licence.example", base: "https://licence.example"},
		{address: "https://licence.example:/", audience: "https://licence.example", base: "https://licence.example"},
		{address: "https://licence.example:8443/API/v1/", audience: "https://licence.example:8443", base: "https://licence.example:8443/API/v1"},
		{address: "https://[2001:DB8::443]:443/a", audience: "https://[2001:db8::443]", base: "https://[2001:db8::443]/a"},
		{address: "http://licence.example"},
	}
	for _, tt := range tests {
		t.Run(tt.address, func(t *testing.T) {
			t.Parallel()
			endpoint := EndpointValue{Address: tt.address}
			if audience, base := endpoint.location(); audience != tt.audience || base != tt.base {
				t.Errorf("location() = %q, %q, want %q, %q", audience, base, tt.audience, tt.base)
			}
		})
	}
}

// Test_endpointAnswer_supersedes pins which of two signed answers is kept.
func Test_endpointAnswer_supersedes(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)
	at := func(status string, issued time.Time) *endpointAnswer {
		answer := pointAnswer(status, issued)
		return &answer
	}
	tests := []struct {
		name        string
		offer, kept *endpointAnswer
		want        bool
	}{
		{name: "the first", offer: at("active", now), want: true},
		{name: "a later yes over a no", offer: at("active", now.Add(time.Second)), kept: at("revoked", now), want: true},
		{name: "an earlier no", offer: at("revoked", now), kept: at("active", now.Add(time.Second))},
		{name: "a yes tied with a no", offer: at("active", now), kept: at("revoked", now)},
		{name: "a no tied with a yes", offer: at("revoked", now), kept: at("active", now), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.offer.supersedes(tt.kept); got != tt.want {
				t.Errorf("supersedes() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestDefaultEndpointFetch pins that a redirect is handed back and not followed, and
// that only a request with a body names a type.
func TestDefaultEndpointFetch(t *testing.T) {
	t.Parallel()

	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen = append(seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("Content-Type")+" "+string(body))
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(server.Close)

	for _, body := range []string{"", "{}"} {
		method := http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
		resp, err := DefaultEndpointFetch(method, server.URL+"/grant", []byte(body))
		if err != nil {
			t.Fatalf("DefaultEndpointFetch() error = %v, want nil", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusTemporaryRedirect {
			t.Errorf("status = %d, want the redirect itself", resp.StatusCode)
		}
	}
	if got, want := strings.Join(seen, "|"), "GET /grant  |POST /grant application/json {}"; got != want {
		t.Errorf("requests = %q, want %q", got, want)
	}
	if _, err := DefaultEndpointFetch("GET", "https://\x7f", nil); !errors.Is(err, coreent.ErrRosterUnreachable) {
		t.Errorf("an address that is none: error = %v, want %v", err, coreent.ErrRosterUnreachable)
	}
}
