package entitlement

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
)

// gitLabTokenVar is the variable the test product names.
const gitLabTokenVar string = "WIDGET_ID_TOKEN"

// Values no output and no error may ever carry.
const (
	personalEmail string = "someone.private@example.invalid"
	personalLogin string = "someone-private"
)

// gitLabClaimsFixture is the claim set of a GitLab job token, personal claims
// included: GitLab always sends them.
type gitLabClaimsFixture struct {
	Issuer         string `json:"iss"`
	Audience       string `json:"aud"`
	Subject        string `json:"sub"`
	NamespaceID    string `json:"namespace_id,omitempty"`
	JobNamespaceID string `json:"job_namespace_id,omitempty"`
	NamespacePath  string `json:"namespace_path"`
	ProjectPath    string `json:"project_path"`
	UserLogin      string `json:"user_login"`
	UserEmail      string `json:"user_email"`
	IssuedAt       int64  `json:"iat,omitempty"`
	NotBefore      int64  `json:"nbf,omitempty"`
	ExpiresAt      int64  `json:"exp,omitempty"`
}

// gitLabWorld is one GitLab instance: a TLS server publishing a key set, and the
// key that signs its tokens.
type gitLabWorld struct {
	server *httptest.Server
	signer *rsa.PrivateKey
	// bundle is the signed roster served at /roster, when a test sets one.
	bundle []byte
	// redirectKeys sends the key-set request to another path of the server.
	redirectKeys bool
	// keyRequests and otherRequests count what reached the server.
	keyRequests   atomic.Int64
	otherRequests atomic.Int64
	// foreignRequests counts what was about to leave for any other host.
	foreignRequests atomic.Int64
}

// fencedTransport lets requests reach one test server and no other host, so a
// verifier that asks a wrong instance is seen asking rather than reaching it.
type fencedTransport struct {
	world *gitLabWorld
	next  http.RoundTripper
}

// RoundTrip refuses and counts a request for any host but the test server's.
func (f fencedTransport) RoundTrip(r *http.Request) (resp *http.Response, err error) {
	if r.URL.Scheme != "https" || r.URL.Host != f.world.host() {
		f.world.foreignRequests.Add(1)

		return nil, errors.New("a request left for another host")
	}

	return f.next.RoundTrip(r)
}

// client reaches the instance and nothing else.
func (w *gitLabWorld) client() *http.Client {
	return &http.Client{Transport: fencedTransport{world: w, next: w.server.Client().Transport}}
}

// newGitLabWorld starts an instance.
func newGitLabWorld(t *testing.T) *gitLabWorld {
	t.Helper()

	seat := newSeatWorld(t)
	world := &gitLabWorld{signer: seat.signer}
	world.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/oauth/discovery/keys" && world.redirectKeys:
			world.keyRequests.Add(1)
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		case r.URL.Path == "/oauth/discovery/keys":
			world.keyRequests.Add(1)
			_, _ = w.Write(seat.jwks)
		case r.URL.Path == "/elsewhere":
			world.otherRequests.Add(1)
			_, _ = w.Write(seat.jwks)
		case r.URL.Path == "/roster":
			_, _ = w.Write(world.bundle)
		default:
			world.otherRequests.Add(1)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(world.server.Close)

	return world
}

// host is the instance's host as an account key spells it.
func (w *gitLabWorld) host() string {
	return strings.TrimPrefix(w.server.URL, "https://")
}

// claims is an ordinary one-hour token's claim set.
func (w *gitLabWorld) claims(now time.Time) gitLabClaimsFixture {
	return gitLabClaimsFixture{
		Issuer:         w.server.URL,
		Audience:       testProduct.CIAudience,
		Subject:        "project_path:" + personalLogin + "/widget:ref_type:branch:ref:main",
		NamespaceID:    "72",
		JobNamespaceID: "72",
		NamespacePath:  personalLogin,
		ProjectPath:    personalLogin + "/widget",
		UserLogin:      personalLogin,
		UserEmail:      personalEmail,
		IssuedAt:       now.Add(-time.Minute).Unix(),
		NotBefore:      now.Add(-time.Minute - 5*time.Second).Unix(),
		ExpiresAt:      now.Add(59 * time.Minute).Unix(),
	}
}

// mint signs a token over claims. HS256 is signed with the PUBLIC modulus, the
// algorithm-confusion attack; "none" carries a signature that is not one.
func (w *gitLabWorld) mint(t *testing.T, header jwtHeaderFixture, claims any) string {
	t.Helper()

	segment := func(value any) string {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("marshalling segment: %v", err)
		}

		return base64.RawURLEncoding.EncodeToString(raw)
	}
	input := segment(header) + "." + segment(claims)

	var signature []byte
	switch header.Algorithm {
	case "HS256":
		mac := hmac.New(sha256.New, w.signer.N.Bytes())
		mac.Write([]byte(input))
		signature = mac.Sum(nil)
	case "none":
		signature = []byte("x")
	default:
		signature = signFixture(t, w.signer, input)
	}

	return input + "." + base64.RawURLEncoding.EncodeToString(signature)
}

// gitLabProduct is testProduct with GitLab switched on.
func gitLabProduct() *ProductValue {
	product := testProduct
	product.GitLabTokenVariable = gitLabTokenVar

	return &product
}

// setCIEnvironment sets every variable the CI path reads, so nothing is
// inherited from the machine the suite runs on.
func setCIEnvironment(t *testing.T, gitLabToken string) {
	t.Helper()

	t.Setenv(actionsTokenURLEnv, "")
	t.Setenv(actionsTokenBearerEnv, "")
	t.Setenv(gitLabTokenVar, gitLabToken)
}

// everythingSaid renders all an error can tell: its sentence, its private half,
// its fields and its chain.
func everythingSaid(err error) string {
	said := fmt.Sprintf("%v %+v %#v %s", err, err, err, diagnose(err))
	for current := err; current != nil; current = errors.Unwrap(current) {
		said += " " + current.Error()
	}

	return said
}

// seatCase is one token presented to one roster.
type seatCase struct {
	name string
	// claims, header and roster edit the ordinary, accepted case.
	claims func(*gitLabClaimsFixture)
	header func(*jwtHeaderFixture)
	roster func(*coreent.RosterValue)
	// token replaces the minted token.
	token string
	// wantErr is the refusal, or nil for a seat.
	wantErr error
	// wantCondition is what the refusal must say, when a case pins it.
	wantCondition string
	// wantKeyFetch is whether the instance may have been asked for its keys.
	wantKeyFetch bool
	reason       string
}

// Test_Service_ciSeat_GitLab pins which GitLab tokens are worth a seat, and that
// an issuer the vendor did not sign is refused before any request.
//
// Sequential: the token arrives in an environment variable.
func Test_Service_ciSeat_GitLab(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	world := newGitLabWorld(t)
	issuer := world.server.URL

	listing := func(issuers ...string) func(*coreent.RosterValue) {
		return func(roster *coreent.RosterValue) { roster.GitLabIssuers = issuers }
	}
	accounts := func(keys ...string) func(*coreent.RosterValue) {
		return func(roster *coreent.RosterValue) {
			roster.CIAccounts = make(map[string]coreent.CIEntitlementValue, len(keys))
			for _, key := range keys {
				roster.CIAccounts[key] = coreent.CIEntitlementValue{}
			}
		}
	}
	window := func(from, to time.Duration) func(*gitLabClaimsFixture) {
		return func(claims *gitLabClaimsFixture) {
			claims.IssuedAt, claims.NotBefore = now.Add(from).Unix(), now.Add(from).Unix()
			claims.ExpiresAt = now.Add(to).Unix()
		}
	}

	tests := []seatCase{
		{name: "a sixty-minute token", wantKeyFetch: true, reason: "what a job with the default timeout carries"},
		{name: "a token exactly at the ceiling", claims: window(-time.Minute, 3*time.Hour-time.Minute), wantKeyFetch: true},
		{name: "a token one second past the ceiling", claims: window(-time.Minute, 3*time.Hour-time.Minute+time.Second), wantErr: coreent.ErrCIUnverifiable, wantKeyFetch: true},

		{name: "no issuer list", roster: listing(), wantErr: coreent.ErrCIUnverifiable, reason: "absence accepts nothing"},
		{name: "an issuer that is not listed", roster: listing("https://gitlab.com"), wantErr: coreent.ErrCIUnverifiable},
		{name: "listed with a trailing slash", roster: listing(issuer + "/"), wantErr: coreent.ErrCIUnverifiable},
		{name: "claimed with a trailing slash", claims: func(c *gitLabClaimsFixture) { c.Issuer = issuer + "/" }, wantErr: coreent.ErrCIUnverifiable},
		{name: "both with a trailing slash", claims: func(c *gitLabClaimsFixture) { c.Issuer = issuer + "/" }, roster: listing(issuer + "/"), wantErr: coreent.ErrCIUnverifiable, reason: "an entry that is not https://host[:port] accepts nothing"},
		{name: "claimed in another case", claims: func(c *gitLabClaimsFixture) { c.Issuer = "HTTPS" + strings.TrimPrefix(issuer, "https") }, wantErr: coreent.ErrCIUnverifiable},
		{name: "another case of the listed host", claims: func(c *gitLabClaimsFixture) { c.Issuer = "https://GitLab.com" }, roster: listing("https://gitlab.com"), wantErr: coreent.ErrCIUnverifiable},
		{name: "another port", claims: func(c *gitLabClaimsFixture) { c.Issuer = "https://gitlab.com:8443" }, roster: listing("https://gitlab.com"), wantErr: coreent.ErrCIUnverifiable},
		{name: "the listed issuer as a prefix", claims: func(c *gitLabClaimsFixture) { c.Issuer = "https://gitlab.com.evil.test" }, roster: listing("https://gitlab.com"), wantErr: coreent.ErrCIUnverifiable},
		{name: "a prefix of the listed issuer", claims: func(c *gitLabClaimsFixture) { c.Issuer = "https://gitlab.co" }, roster: listing("https://gitlab.com"), wantErr: coreent.ErrCIUnverifiable},
		{name: "plain http, listed", claims: func(c *gitLabClaimsFixture) { c.Issuer = "http://" + world.host() }, roster: listing("http://" + world.host()), wantErr: coreent.ErrCIUnverifiable},
		{name: "an empty issuer, listed", claims: func(c *gitLabClaimsFixture) { c.Issuer = "" }, roster: listing(""), wantErr: coreent.ErrCIUnverifiable},

		{name: "another audience", claims: func(c *gitLabClaimsFixture) { c.Audience = "https://vault.example.com" }, wantErr: coreent.ErrCIUnverifiable, wantKeyFetch: true},
		{name: "expired", claims: window(-time.Hour, -time.Minute*10), wantErr: coreent.ErrCIUnverifiable, wantKeyFetch: true},
		{name: "expired inside the skew allowance", claims: window(-time.Hour, -time.Second), wantErr: coreent.ErrCIUnverifiable, wantKeyFetch: true, reason: "the grant would be born dead"},
		{name: "issued in the future", claims: window(10*time.Minute, time.Hour), wantErr: coreent.ErrCIUnverifiable, wantKeyFetch: true},
		{name: "not usable yet", claims: func(c *gitLabClaimsFixture) { c.NotBefore = now.Add(10 * time.Minute).Unix() }, wantErr: coreent.ErrCIUnverifiable, wantKeyFetch: true},
		{name: "no expiry", claims: func(c *gitLabClaimsFixture) { c.ExpiresAt = 0 }, wantErr: coreent.ErrCIUnverifiable, wantKeyFetch: true},
		{name: "no issue date", claims: func(c *gitLabClaimsFixture) { c.IssuedAt = 0 }, wantErr: coreent.ErrCIUnverifiable, wantKeyFetch: true},

		{name: "alg none", header: func(h *jwtHeaderFixture) { h.Algorithm = "none" }, wantErr: coreent.ErrCIUnverifiable},
		{name: "alg HS256 over the public key", header: func(h *jwtHeaderFixture) { h.Algorithm = "HS256" }, wantErr: coreent.ErrCIUnverifiable},
		{name: "an unknown kid", header: func(h *jwtHeaderFixture) { h.KeyID = "other" }, wantErr: coreent.ErrCIUnknownKey, wantKeyFetch: true},
		{name: "not a token", token: "$" + gitLabTokenVar, wantErr: coreent.ErrCIUnverifiable},
		{name: "an oversized token", token: strings.Repeat("a", maxTokenBytes+1), wantErr: coreent.ErrCIUnverifiable},

		{name: "no namespace id", claims: func(c *gitLabClaimsFixture) { c.NamespaceID = "" }, wantErr: coreent.ErrCIUnverifiable, wantKeyFetch: true},
		{name: "a path as the namespace id", claims: func(c *gitLabClaimsFixture) { c.NamespaceID, c.JobNamespaceID = "my-group", "my-group" }, wantErr: coreent.ErrCIUnverifiable, wantKeyFetch: true},
		{name: "a job of another namespace", claims: func(c *gitLabClaimsFixture) { c.JobNamespaceID = "73" }, wantErr: coreent.ErrCIUnverifiable, wantCondition: "the job runs in another namespace", wantKeyFetch: true, reason: "a seat covers its own account's jobs"},
		{name: "an instance that predates job_namespace_id", claims: func(c *gitLabClaimsFixture) { c.JobNamespaceID = "" }, wantErr: coreent.ErrCIUnverifiable, wantCondition: "no job_namespace_id, which needs GitLab 18.4", wantKeyFetch: true, reason: "the token has to name the namespace that runs the job"},

		{name: "no CI account at all", roster: accounts(), wantErr: coreent.ErrCINotEntitled},
		{name: "the same number, legacy", roster: accounts("72"), wantErr: coreent.ErrCINotEntitled, wantKeyFetch: true},
		{name: "the same number, github", roster: accounts("github:72"), wantErr: coreent.ErrCINotEntitled, wantKeyFetch: true},
		{name: "the same number, another instance", roster: accounts("gitlab:gitlab.com:72"), wantErr: coreent.ErrCINotEntitled, wantKeyFetch: true},
		{
			name: "a term that is over",
			roster: func(r *coreent.RosterValue) {
				r.CIAccounts["gitlab:"+world.host()+":72"] = coreent.CIEntitlementValue{ExpiresAt: now.Add(-time.Hour)}
			},
			wantErr:      coreent.ErrCINotEntitled,
			wantKeyFetch: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkSeatCase(t, world, &tt, now)
		})
	}
}

// checkSeatCase presents one token and checks the answer, the requests made and
// that nothing personal was said.
func checkSeatCase(t *testing.T, world *gitLabWorld, tt *seatCase, now time.Time) {
	t.Helper()

	claims := world.claims(now)
	header := jwtHeaderFixture{Algorithm: "RS256", KeyID: "k1", Type: "JWT"}
	roster := &coreent.RosterValue{
		IssuedAt:      now.Add(-time.Minute),
		ExpiresAt:     now.Add(10 * time.Hour),
		CIAccounts:    map[string]coreent.CIEntitlementValue{"gitlab:" + world.host() + ":72": {}},
		GitLabIssuers: []string{world.server.URL},
	}
	if tt.claims != nil {
		tt.claims(&claims)
	}
	if tt.header != nil {
		tt.header(&header)
	}
	if tt.roster != nil {
		tt.roster(roster)
	}
	token := tt.token
	if token == "" {
		token = world.mint(t, header, claims)
	}
	setCIEnvironment(t, token)
	world.keyRequests.Store(0)
	world.otherRequests.Store(0)
	world.foreignRequests.Store(0)

	svc := NewServiceWithGetter(world.client(), stubIdentity{}, nil, gitLabProduct())
	grant, err := svc.ciSeat(roster, now)

	if fetched := world.keyRequests.Load() > 0; fetched != tt.wantKeyFetch {
		t.Errorf("key set fetched = %v, want %v (%s)", fetched, tt.wantKeyFetch, tt.reason)
	}
	if other := world.otherRequests.Load() + world.foreignRequests.Load(); other != 0 {
		t.Errorf("%d requests left for another address", other)
	}
	said := everythingSaid(err) + fmt.Sprintf("%+v", grant)
	for _, secret := range []string{personalEmail, personalLogin, token} {
		if strings.Contains(said, secret) {
			t.Errorf("the answer carries %q: %s", secret, said)
		}
	}
	if tt.wantErr != nil {
		if !errors.Is(err, tt.wantErr) {
			t.Fatalf("ciSeat() error = %v, want %v (%s)", err, tt.wantErr, tt.reason)
		}
		if grant != (coreent.GrantValue{}) {
			t.Errorf("ciSeat() = %+v on a refusal, want nothing", grant)
		}
		if !strings.Contains(said, tt.wantCondition) {
			t.Errorf("the refusal does not say %q: %s", tt.wantCondition, said)
		}

		return
	}
	if err != nil {
		t.Fatalf("ciSeat() error = %s, want a seat (%s)", everythingSaid(err), tt.reason)
	}
	want := coreent.CIAccountValue{Provider: coreent.CIProviderGitLab, Host: world.host(), ID: "72"}
	if grant.CI != want {
		t.Errorf("grant.CI = %+v, want %+v", grant.CI, want)
	}
	if grant.Subject != "ci:gitlab:"+world.host()+":72" {
		t.Errorf("grant.Subject = %q, want the account key", grant.Subject)
	}
	if !grant.NotAfter.Equal(time.Unix(claims.ExpiresAt, 0)) {
		t.Errorf("grant.NotAfter = %v, want the token's own expiry", grant.NotAfter)
	}
}

// Test_Service_ciSeat_GitLab_refusesARedirect pins that the key set comes from
// the signed address or from nowhere, whatever client was injected.
func Test_Service_ciSeat_GitLab_refusesARedirect(t *testing.T) {
	now := time.Now().Truncate(time.Second)

	tests := []struct {
		name string
		// getter builds the client under test from the server's own.
		getter func(*http.Client) Getter
		// wantFollowed is whether the client itself went there.
		wantFollowed bool
	}{
		{name: "an http client is told not to follow", getter: func(c *http.Client) Getter { return c }},
		{name: "a getter that followed is caught", getter: func(c *http.Client) Getter { return stubGet(c.Get) }, wantFollowed: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			world := newGitLabWorld(t)
			world.redirectKeys = true
			setCIEnvironment(t, world.mint(t, jwtHeaderFixture{Algorithm: "RS256", KeyID: "k1", Type: "JWT"}, world.claims(now)))
			roster := &coreent.RosterValue{
				ExpiresAt:     now.Add(time.Hour),
				CIAccounts:    map[string]coreent.CIEntitlementValue{"gitlab:" + world.host() + ":72": {}},
				GitLabIssuers: []string{world.server.URL},
			}

			_, err := NewServiceWithGetter(tt.getter(world.client()), stubIdentity{}, nil, gitLabProduct()).ciSeat(roster, now)
			if !errors.Is(err, coreent.ErrCIUnverifiable) {
				t.Errorf("ciSeat() error = %v, want ErrCIUnverifiable", err)
			}
			if errors.Is(err, coreent.ErrRosterUnreachable) {
				t.Errorf("ciSeat() error = %v, want no roster vocabulary", err)
			}
			if followed := world.otherRequests.Load() > 0; followed != tt.wantFollowed {
				t.Errorf("redirect followed = %v, want %v", followed, tt.wantFollowed)
			}
		})
	}
}

// Test_Service_Verify_GitLab pins the whole path over a vendor-signed roster,
// and that the CI path stays closed or open with the product's variable.
func Test_Service_Verify_GitLab(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	vendor, vendorKey, keyErr := ed25519.GenerateKey(nil)
	if keyErr != nil {
		t.Fatalf("generating vendor key: %v", keyErr)
	}
	world := newGitLabWorld(t)
	token := world.mint(t, jwtHeaderFixture{Algorithm: "RS256", KeyID: "k1", Type: "JWT"}, world.claims(now))

	tests := []struct {
		name     string
		variable string
		token    string
		issuers  []string
		relaxed  bool
		wantErr  error
		reason   string
	}{
		{name: "a covered job", variable: gitLabTokenVar, token: token, issuers: []string{world.server.URL}},
		{name: "an unlisted issuer is final", variable: gitLabTokenVar, token: token, wantErr: coreent.ErrCIUnverifiable, reason: "a device key must not stand in for a seat"},
		{name: "a relaxed roster tries the device", variable: gitLabTokenVar, token: token, relaxed: true, wantErr: coreent.ErrNoLicense},
		{name: "a product that names no variable", token: token, issuers: []string{world.server.URL}, wantErr: coreent.ErrNoLicense, reason: "GitLab is off by default"},
		{name: "a job that declares no token", variable: gitLabTokenVar, issuers: []string{world.server.URL}, wantErr: coreent.ErrNoLicense},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setCIEnvironment(t, tt.token)
			world.bundle = signBundle(t, vendorKey, coreent.RosterValue{
				IssuedAt:      now.Add(-time.Minute),
				ExpiresAt:     now.Add(10 * time.Hour),
				Subjects:      map[string]coreent.SubjectValue{},
				CIAccounts:    map[string]coreent.CIEntitlementValue{"gitlab:" + world.host() + ":72": {}},
				CIRelaxed:     tt.relaxed,
				GitLabIssuers: tt.issuers,
			})
			product := gitLabProduct()
			product.GitLabTokenVariable = tt.variable
			product.Origins = []coreent.OriginValue{{Name: "primary", BundleURL: world.server.URL + "/roster"}}

			grant, err := NewServiceWithGetter(world.client(), stubIdentity{discoverErr: coreent.ErrNoLicense}, vendor, product).Verify(now)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Verify() error = %s, want %v (%s)", everythingSaid(err), tt.wantErr, tt.reason)
			}
			if strings.Contains(everythingSaid(err), personalLogin) || strings.Contains(everythingSaid(err), personalEmail) {
				t.Errorf("Verify() error names a person: %s", everythingSaid(err))
			}
			if tt.wantErr == nil && grant.CI.Provider != coreent.CIProviderGitLab {
				t.Errorf("Verify() grant.CI = %+v, want GitLab's", grant.CI)
			}
		})
	}
}

// Test_Service_ciSeat_GitHubKeepsItsCeiling pins that GitLab's longer ceiling is
// GitLab's alone, that the two forges share no account, and that GitHub answers
// when both environments are present.
func Test_Service_ciSeat_GitHubKeepsItsCeiling(t *testing.T) {
	now := time.Now().Truncate(time.Second)

	tests := []struct {
		name    string
		window  time.Duration
		account string
		wantErr error
	}{
		{name: "thirty minutes, legacy key", window: 30 * time.Minute, account: "42"},
		{name: "thirty minutes, prefixed key", window: 30 * time.Minute, account: "github:42"},
		{name: "one second more", window: 30*time.Minute + time.Second, account: "github:42", wantErr: coreent.ErrCIUnverifiable},
		{name: "sixty minutes", window: time.Hour, account: "github:42", wantErr: coreent.ErrCIUnverifiable},
		{name: "the same number, gitlab", window: 30 * time.Minute, account: "gitlab:gitlab.com:42", wantErr: coreent.ErrCINotEntitled},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			world := newSeatWorld(t)
			issued := now.Add(-time.Minute)
			token := world.mint(t, issued, issued.Add(tt.window), "42", testProduct.CIAudience)
			setCIEnvironment(t, "not-a-token")
			t.Setenv(actionsTokenURLEnv, "https://pipelines.actions.githubusercontent.com/token")
			t.Setenv(actionsTokenBearerEnv, "runner-secret")

			answer := func(body string) (*http.Response, error) {
				recorder := httptest.NewRecorder()
				_, _ = recorder.WriteString(body)

				return recorder.Result(), nil
			}
			svc := NewServiceWithGetter(stubGet(func(string) (*http.Response, error) {
				return answer(string(world.jwks))
			}), stubIdentity{}, nil, gitLabProduct()).WithBearerFetch(func(string, string) (*http.Response, error) {
				return answer(`{"value":"` + token + `"}`)
			})

			grant, err := svc.ciSeat(&coreent.RosterValue{
				ExpiresAt:     now.Add(10 * time.Hour),
				CIAccounts:    map[string]coreent.CIEntitlementValue{tt.account: {}},
				GitLabIssuers: []string{ActionsIssuer},
			}, now)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("ciSeat() error = %v, want %v", err, tt.wantErr)
			}
			want := coreent.CIAccountValue{Provider: coreent.CIProviderGitHub, Host: "github.com", ID: "42"}
			if tt.wantErr == nil && (grant.CI != want || grant.Subject != "ci:kodflow/widget") {
				t.Errorf("ciSeat() = %+v, want account %+v and the repository as its subject", grant, want)
			}
		})
	}
}
