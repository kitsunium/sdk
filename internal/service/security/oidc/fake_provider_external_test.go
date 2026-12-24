package oidc_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kitsunium/sdk/internal/core/security/secret"
	"github.com/kitsunium/sdk/internal/kernel/clock"
	"github.com/kitsunium/sdk/internal/service/security/oidc"
)

// epoch is every test's "now".
var epoch = time.Date(2026, time.December, 24, 12, 0, 0, 0, time.UTC)

// The planted values. None may appear in an error or a log.
const (
	plantedSecret  = "planted-client-secret"
	plantedCode    = "planted-code"
	plantedAccess  = "planted-access-token"
	plantedRefresh = "planted-refresh-token"
	clientID       = "client-1"
	redirectURL    = "https://app.example/callback"
)

// signingKeys are generated once: an RSA key costs far more to make than to use.
var signingKeys = sync.OnceValue(func() [2]*rsa.PrivateKey {
	var keys [2]*rsa.PrivateKey
	for i := range keys {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		keys[i] = key
	}
	return keys
})

// fakeProvider is an identity provider in this process. Each test sets what it
// answers; every request is counted by path.
type fakeProvider struct {
	server *httptest.Server
	mu     sync.Mutex
	// discovery holds the members that override or extend the document; a nil
	// value removes one.
	discovery map[string]any
	// keys is what the key endpoint serves, kid to key.
	keys map[string]*rsa.PrivateKey
	// cacheControl is the key endpoint's header.
	cacheControl string
	// handlers replaces the answer of a path.
	handlers map[string]http.HandlerFunc
	// token is the token endpoint's JSON answer.
	token map[string]any
	// lastForm and lastHeader are the last token request's.
	lastForm   url.Values
	lastHeader http.Header
	hits       map[string]int
}

// newFakeProvider starts one on a loopback address.
func newFakeProvider(t *testing.T) *fakeProvider {
	t.Helper()
	fake := &fakeProvider{
		discovery: map[string]any{},
		keys:      map[string]*rsa.PrivateKey{"k1": signingKeys()[0]},
		handlers:  map[string]http.HandlerFunc{},
		token: map[string]any{
			"access_token": plantedAccess, "refresh_token": plantedRefresh,
			"token_type": "Bearer", "expires_in": 3600, "scope": "openid email",
		},
		hits: map[string]int{},
	}
	fake.server = httptest.NewServer(fake)
	t.Cleanup(fake.server.Close)
	return fake
}

// issuer is the fake's identifier.
func (f *fakeProvider) issuer() string { return f.server.URL }

// count reports how many requests path received, or all of them for "".
func (f *fakeProvider) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if path != "" {
		return f.hits[path]
	}
	total := 0
	for _, n := range f.hits {
		total += n
	}
	return total
}

// set changes the fake under its lock.
func (f *fakeProvider) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

// ServeHTTP answers the four endpoints.
func (f *fakeProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.hits[r.URL.Path]++
	handler := f.handlers[r.URL.Path]
	f.mu.Unlock()
	if handler != nil {
		handler(w, r)
		return
	}
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		f.writeJSON(w, http.StatusOK, f.document())
	case "/keys":
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.cacheControl != "" {
			w.Header().Set("Cache-Control", f.cacheControl)
		}
		f.writeJSON(w, http.StatusOK, map[string]any{"keys": publicKeys(f.keys)})
	case "/token":
		_ = r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		f.lastForm, f.lastHeader = r.PostForm, r.Header
		f.writeJSON(w, http.StatusOK, f.token)
	case "/userinfo":
		if r.Header.Get("Authorization") != "Bearer "+plantedAccess {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.writeJSON(w, http.StatusOK, map[string]any{"sub": "alice", "email": "alice@example.com", "iss": "ignored"})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// document renders the discovery document with the test's overrides.
func (f *fakeProvider) document() map[string]any {
	document := map[string]any{
		"issuer":                                f.server.URL,
		"authorization_endpoint":                f.server.URL + "/authorize",
		"token_endpoint":                        f.server.URL + "/token",
		"userinfo_endpoint":                     f.server.URL + "/userinfo",
		"jwks_uri":                              f.server.URL + "/keys",
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"plain", "S256"},
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	maps.Copy(document, f.discovery)
	maps.DeleteFunc(document, func(_ string, value any) bool { return value == nil })
	return document
}

// writeJSON writes one JSON answer.
func (f *fakeProvider) writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// publicKeys renders keys as JWK Set members.
func publicKeys(keys map[string]*rsa.PrivateKey) []map[string]string {
	members := make([]map[string]string, 0, len(keys))
	for kid, key := range keys {
		members = append(members, map[string]string{
			"kty": "RSA", "use": "sig", "alg": "RS256", "kid": kid,
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		})
	}
	return members
}

// claims is a claim set the fake would mint for nonce, with overrides; a nil
// value removes one.
func (f *fakeProvider) claims(nonce string, overrides map[string]any) map[string]any {
	set := map[string]any{
		"iss": f.issuer(), "sub": "alice", "aud": clientID, "nonce": nonce,
		"iat": epoch.Unix(), "exp": epoch.Add(5 * time.Minute).Unix(),
	}
	maps.Copy(set, overrides)
	maps.DeleteFunc(set, func(_ string, value any) bool { return value == nil })
	return set
}

// mint signs claims under key with an RS256 header naming kid.
func mint(tb testing.TB, key *rsa.PrivateKey, kid string, claims map[string]any) string {
	tb.Helper()
	header := map[string]string{"alg": "RS256", "typ": "JWT"}
	if kid != "" {
		header["kid"] = kid
	}
	input := encodePart(tb, header) + "." + encodePart(tb, claims)
	digest := sha256.Sum256([]byte(input))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		tb.Fatalf("SignPKCS1v15: %v", err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(signature)
}

// encodePart renders one JWS segment.
func encodePart(tb testing.TB, part any) string {
	tb.Helper()
	raw, err := json.Marshal(part)
	if err != nil {
		tb.Fatalf("Marshal: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// config is a client of the fake, with the test's changes applied.
func (f *fakeProvider) config(changes ...func(*oidc.Config)) oidc.Config {
	cfg := oidc.Config{
		Issuer: f.issuer(), ClientID: clientID, ClientSecret: secret.FromString(plantedSecret),
		RedirectURL: redirectURL, Scopes: []string{"openid", "email"},
		Clock: clock.NewManualClock(epoch),
	}
	for _, change := range changes {
		change(&cfg)
	}
	return cfg
}

// discover returns a provider discovered from the fake.
func (f *fakeProvider) discover(t *testing.T, changes ...func(*oidc.Config)) *oidc.Provider {
	t.Helper()
	provider, err := oidc.Discover(t.Context(), f.config(changes...))
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	return provider
}

// noLeak fails when err shows a planted value under any verb.
func noLeak(t *testing.T, err error) {
	t.Helper()
	for _, verb := range []string{"%v", "%+v", "%#v"} {
		if text := fmt.Sprintf(verb, err); strings.Contains(text, "planted") {
			t.Errorf("the error shows a planted value: %s", text)
		}
	}
	for cause := err; cause != nil; {
		if strings.Contains(cause.Error(), "planted") {
			t.Errorf("a cause shows a planted value: %v", cause)
		}
		unwrapper, ok := cause.(interface{ Unwrap() error })
		if !ok {
			return
		}
		cause = unwrapper.Unwrap()
	}
}
