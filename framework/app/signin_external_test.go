package app_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kitsunium/sdk/framework/app"
	_ "github.com/kitsunium/sdk/framework/app/studio"
	"github.com/kitsunium/sdk/pkg/v1/clock"
	"github.com/kitsunium/sdk/pkg/v1/crypto"
	"github.com/kitsunium/sdk/pkg/v1/security/oidc"
	"github.com/kitsunium/sdk/pkg/v1/security/secret"
	"github.com/kitsunium/sdk/pkg/v1/security/session"
	"github.com/kitsunium/sdk/pkg/v1/security/token"
)

// identityProvider is an OpenID Connect provider that signs its one user in
// without asking.
type identityProvider struct {
	server *httptest.Server
	key    ed25519.PrivateKey
	mu     sync.Mutex
	// sent is what the last authorization request carried, and carried every
	// secret that travelled in an address.
	sent    url.Values
	carried []string
}

// newIdentityProvider starts one.
func newIdentityProvider(t *testing.T) *identityProvider {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p := &identityProvider{key: key}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		p.answer(w, map[string]any{
			"issuer": p.server.URL, "authorization_endpoint": p.server.URL + "/authorize",
			"token_endpoint": p.server.URL + "/token", "jwks_uri": p.server.URL + "/keys",
			"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
			"id_token_signing_alg_values_supported": []string{"EdDSA"}, "code_challenge_methods_supported": []string{"S256"},
		})
	})
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, _ *http.Request) {
		p.answer(w, map[string]any{"keys": []map[string]string{{
			"kty": "OKP", "crv": "Ed25519", "use": "sig", "alg": "EdDSA", "kid": "k1",
			"x": base64.RawURLEncoding.EncodeToString(key.Public().(ed25519.PublicKey)),
		}}})
	})
	mux.HandleFunc("GET /authorize", p.authorize)
	mux.HandleFunc("POST /token", p.token)
	p.server = httptest.NewServer(mux)
	t.Cleanup(p.server.Close)
	return p
}

// answer writes one JSON answer.
func (p *identityProvider) answer(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

// authorize sends the browser back with a code.
func (p *identityProvider) authorize(w http.ResponseWriter, r *http.Request) {
	query, code := r.URL.Query(), rand.Text()
	p.mu.Lock()
	p.sent = query
	p.carried = append(p.carried, code, query.Get("state"), query.Get("nonce"), query.Get("code_challenge"))
	p.mu.Unlock()
	back := url.Values{"code": {code}, "state": {query.Get("state")}}
	http.Redirect(w, r, query.Get("redirect_uri")+"?"+back.Encode(), http.StatusFound)
}

// token exchanges the code, against its verifier.
func (p *identityProvider) token(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	sent := p.sent
	p.mu.Unlock()
	verifier := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
	if base64.RawURLEncoding.EncodeToString(verifier[:]) != sent.Get("code_challenge") {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	now := time.Now()
	header, _ := json.Marshal(map[string]string{"alg": "EdDSA", "typ": "JWT", "kid": "k1"})
	claims, _ := json.Marshal(map[string]any{
		"iss": p.server.URL, "sub": "4242", "aud": sent.Get("client_id"), "nonce": sent.Get("nonce"),
		"iat": now.Unix(), "exp": now.Add(2 * time.Minute).Unix(),
	})
	signed := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	p.answer(w, map[string]any{
		"access_token": "opaque", "token_type": "Bearer", "expires_in": 60,
		"id_token": signed + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(p.key, []byte(signed))),
	})
}

// logBuffer is a log the server's goroutines and the test share.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write keeps p.
func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// String is what was written so far.
func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// startSignIn runs the example's service in front of p, its log in the
// returned buffer.
func startSignIn(t *testing.T, p *identityProvider) (*app.App, *logBuffer) {
	t.Helper()
	t.Setenv("SIGNIN_ACCESS_LOG", "all")
	store, err := session.NewMemoryStore(session.Config{IdleTimeout: 30 * time.Minute, AbsoluteTimeout: 12 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	key, err := crypto.NewKey([]byte(strings.Repeat("k", crypto.KeyLen)))
	if err != nil {
		t.Fatal(err)
	}
	sealer, err := session.NewSealer(key, "sign-in")
	if err != nil {
		t.Fatal(err)
	}
	signIn, logs := &SignIn{Store: store, Sealer: sealer}, &logBuffer{}
	// dev: the cookies travel over http, on this machine.
	a := app.NewApp("signin", signIn.Service()).With(app.InMemory(), app.Env(app.EnvDev),
		app.Listen("127.0.0.1:0"), app.Analyze(false), app.Logs(logs))
	if err := a.Start(t.Context()); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := a.Stop(ctx); err != nil {
			t.Errorf("stop: %v", err)
		}
	})
	provider, err := oidc.Discover(t.Context(), oidc.Config{
		Issuer: p.server.URL, ClientID: "shop", ClientSecret: secret.FromString("s3cret"),
		RedirectURL: a.URL() + callbackPath, Scopes: []string{"openid"}, SigningAlgorithm: token.AlgorithmEdDSA,
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	// Built here for the address the test listens on; no request came yet.
	if signIn.Flow, err = oidc.NewFlow(provider, store, oidc.FlowConfig{}); err != nil {
		t.Fatalf("NewFlow: %v", err)
	}
	return a, logs
}

// A sign-in nobody finished leaves nothing behind once the example's job ran.
func TestTheExampleSweepsAbandonedSignIns(t *testing.T) {
	clk := clock.NewManualClock(time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC))
	store, err := session.NewMemoryStore(session.Config{IdleTimeout: time.Minute, AbsoluteTimeout: time.Hour, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.New(t.Context()); err != nil {
		t.Fatal(err)
	}
	clk.Advance(2 * time.Minute)
	if err := (&SignIn{Store: store}).Sweep(t.Context()); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if left, err := store.(session.Sweeper).Sweep(t.Context()); err != nil || left != 0 {
		t.Errorf("the job left %d expired sessions, %v", left, err)
	}
}

// The example signs a user in through its two redirects, and the addresses of
// neither are written anywhere.
func TestASignInIsTwoRedirects(t *testing.T) {
	p := newIdentityProvider(t)
	a, logs := startSignIn(t, p)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	var callback string
	client := &http.Client{Jar: jar, CheckRedirect: func(r *http.Request, _ []*http.Request) error {
		if r.URL.Path == callbackPath {
			callback = r.URL.String()
		}
		return nil
	}}
	visit := func(address string) (status int, path, body string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, resp.Request.URL.Path, string(raw)
	}
	if status, _, _ := visit(a.URL() + "/me"); status != http.StatusUnauthorized {
		t.Errorf("before the sign-in, /me answered %d", status)
	}
	status, path, body := visit(a.URL() + "/login")
	if status != http.StatusOK || path != "/me" || !strings.Contains(body, p.server.URL+"#4242") {
		t.Fatalf("the sign-in ended on %s with %d %s\n%s", path, status, body, logs)
	}
	site, err := url.Parse(a.URL())
	if err != nil {
		t.Fatal(err)
	}
	if cookies := jar.Cookies(site); len(cookies) != 1 || cookies[0].Name != userCookie {
		t.Errorf("the browser keeps %v, want the user's session alone", cookies)
	}
	// The same callback again: the sign-in is consumed.
	if status, _, _ := visit(callback); status != http.StatusUnauthorized {
		t.Errorf("a second callback answered %d", status)
	}
	_, _, traces := visit(a.URL() + "/_app/api/traces")
	written := logs.String() + traces
	if !strings.Contains(written, callbackPath) || !strings.Contains(traces, "accounts/endpoint/callback") {
		t.Errorf("neither the log nor the traces say a callback came:\n%s", written)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, value := range p.carried {
		if value == "" || strings.Contains(written, value) {
			t.Errorf("%q, carried by an address, was written:\n%s", value, written)
		}
	}
}
