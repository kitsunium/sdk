package oidc_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// signingKey is generated once: an RSA key costs far more to make than to use.
var signingKey = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

// part renders one base64url JSON segment of a JWS.
func part(tb testing.TB, value any) string {
	tb.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		tb.Fatalf("Marshal: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// mintIDToken signs claims with RS256 under the key identifier "k1".
func mintIDToken(tb testing.TB, claims map[string]any) string {
	tb.Helper()
	input := part(tb, map[string]string{"alg": "RS256", "typ": "JWT", "kid": "k1"}) + "." + part(tb, claims)
	digest := sha256.Sum256([]byte(input))
	signature, err := rsa.SignPKCS1v15(rand.Reader, signingKey(), crypto.SHA256, digest[:])
	if err != nil {
		tb.Fatalf("SignPKCS1v15: %v", err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(signature)
}

// keySet is the JWK Set that publishes signingKey.
func keySet() map[string]any {
	public := signingKey().PublicKey
	return map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "k1",
		"n": base64.RawURLEncoding.EncodeToString(public.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(public.E)).Bytes()),
	}}}
}

// answerJSON writes one JSON answer.
func answerJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

// gitLab is a provider shaped like a GitLab instance: its discovery document as
// gitlab.com serves it, its keys at /oauth/discovery/keys, and the group claim
// GitLab adds to an ID token.
type gitLab struct {
	server *httptest.Server
	// nonces remembers, per code, the nonce the authorization request carried;
	// challenges the PKCE challenge.
	mu         sync.Mutex
	nonces     map[string]string
	challenges map[string]string
	// tokenRequests counts what reached the token endpoint.
	tokenRequests int
	tb            testing.TB
}

// newGitLab starts one.
func newGitLab(tb testing.TB) *gitLab {
	tb.Helper()
	fake := &gitLab{nonces: map[string]string{}, challenges: map[string]string{}, tb: tb}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		answerJSON(w, map[string]any{
			"issuer":                                fake.server.URL,
			"authorization_endpoint":                fake.server.URL + "/oauth/authorize",
			"token_endpoint":                        fake.server.URL + "/oauth/token",
			"userinfo_endpoint":                     fake.server.URL + "/oauth/userinfo",
			"jwks_uri":                              fake.server.URL + "/oauth/discovery/keys",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
			"code_challenge_methods_supported":      []string{"plain", "S256"},
			"claims_supported":                      []string{"iss", "sub", "aud", "exp", "iat", "groups_direct"},
		})
	})
	mux.HandleFunc("GET /oauth/discovery/keys", func(w http.ResponseWriter, _ *http.Request) { answerJSON(w, keySet()) })
	mux.HandleFunc("GET /oauth/authorize", fake.authorize)
	mux.HandleFunc("POST /oauth/token", fake.token)
	fake.server = httptest.NewServer(mux)
	tb.Cleanup(fake.server.Close)
	return fake
}

// authorize signs the user in without asking and sends the browser back.
func (g *gitLab) authorize(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	if query.Get("code_challenge_method") != "S256" || query.Get("response_type") != "code" {
		http.Error(w, "unsupported", http.StatusBadRequest)
		return
	}
	code := rand.Text()
	g.mu.Lock()
	g.nonces[code], g.challenges[code] = query.Get("nonce"), query.Get("code_challenge")
	g.mu.Unlock()
	back := url.Values{"code": {code}, "state": {query.Get("state")}}
	http.Redirect(w, r, query.Get("redirect_uri")+"?"+back.Encode(), http.StatusFound)
}

// token exchanges a code once, against its verifier.
func (g *gitLab) token(w http.ResponseWriter, r *http.Request) {
	id, _, _ := r.BasicAuth()
	code := r.PostFormValue("code")
	digest := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
	g.mu.Lock()
	nonce, challenge := g.nonces[code], g.challenges[code]
	delete(g.challenges, code)
	g.tokenRequests++
	g.mu.Unlock()
	if challenge == "" || base64.RawURLEncoding.EncodeToString(digest[:]) != challenge {
		w.WriteHeader(http.StatusBadRequest)
		answerJSON(w, map[string]string{"error": "invalid_grant"})
		return
	}
	now := time.Now()
	answerJSON(w, map[string]any{
		"access_token": "gitlab-access", "token_type": "Bearer", "expires_in": 7200, "scope": "openid email",
		"id_token": mintIDToken(g.tb, map[string]any{
			"iss": g.server.URL, "sub": "4242", "aud": id, "nonce": nonce,
			"iat": now.Unix(), "exp": now.Add(2 * time.Minute).Unix(), "auth_time": now.Unix(),
			"groups_direct": []string{"platform", "platform/security"},
		}),
	})
}

// gitHubActions is the issuer of GitHub Actions job tokens: its metadata names a
// key set and no endpoint at all.
type gitHubActions struct {
	server      *httptest.Server
	keyRequests atomic.Int64
	tb          testing.TB
}

// newGitHubActions starts one, with the members GitHub publishes.
func newGitHubActions(tb testing.TB) *gitHubActions {
	tb.Helper()
	fake := &gitHubActions{tb: tb}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		answerJSON(w, map[string]any{
			"issuer":                                fake.server.URL,
			"jwks_uri":                              fake.server.URL + "/.well-known/jwks",
			"subject_types_supported":               []string{"public", "pairwise"},
			"response_types_supported":              []string{"id_token"},
			"claims_supported":                      []string{"sub", "aud", "exp", "iat", "iss", "jti", "nbf", "ref", "repository"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"scopes_supported":                      []string{"openid"},
		})
	})
	mux.HandleFunc("GET /.well-known/jwks", func(w http.ResponseWriter, _ *http.Request) {
		fake.keyRequests.Add(1)
		answerJSON(w, keySet())
	})
	fake.server = httptest.NewServer(mux)
	tb.Cleanup(fake.server.Close)
	return fake
}

// jobToken mints the token of a job on the default branch, with changes; a nil
// one removes the claim.
func (g *gitHubActions) jobToken(audience string, changes map[string]any) string {
	now := time.Now()
	claims := map[string]any{
		"iss": g.server.URL, "aud": audience, "jti": rand.Text(),
		"sub": "repo:octo/app:ref:refs/heads/main",
		"iat": now.Unix(), "nbf": now.Add(-5 * time.Minute).Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		"repository": "octo/app", "repository_id": "123456", "repository_owner_id": "77",
		"ref": "refs/heads/main", "ref_type": "branch", "event_name": "push",
		"workflow_ref": "octo/app/.github/workflows/deploy.yml@refs/heads/main",
	}
	maps.Copy(claims, changes)
	maps.DeleteFunc(claims, func(_ string, value any) bool { return value == nil })
	return mintIDToken(g.tb, claims)
}

// jobToken mints the token of a CI job on the default branch, with changes; a
// nil one removes the claim.
func (g *gitLab) jobToken(audience string, changes map[string]any) string {
	now := time.Now()
	claims := map[string]any{
		"iss": g.server.URL, "aud": audience, "jti": rand.Text(),
		"sub": "project_path:group/app:ref_type:branch:ref:main",
		"iat": now.Unix(), "nbf": now.Add(-5 * time.Second).Unix(), "exp": now.Add(time.Hour).Unix(),
		"project_id": "42", "job_project_id": "42", "project_path": "group/app",
		"ref": "main", "ref_type": "branch", "ref_path": "refs/heads/main", "ref_protected": "true",
		"pipeline_source": "push",
	}
	maps.Copy(claims, changes)
	maps.DeleteFunc(claims, func(_ string, value any) bool { return value == nil })
	return mintIDToken(g.tb, claims)
}

// newGitHub starts a provider shaped like a GitHub OAuth application: no
// discovery an application can use for a user, no userinfo endpoint and no ID
// token; a form unless JSON is asked for; errors with a 200; scopes separated
// by commas. Its API, on another host at GitHub, is under the same address.
func newGitHub(tb testing.TB) *httptest.Server {
	tb.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		answer := map[string]string{"access_token": "github-access", "token_type": "bearer", "scope": "read:user,user:email"}
		if r.PostFormValue("code") != "good" || r.PostFormValue("client_secret") == "" || r.PostFormValue("code_verifier") == "" {
			answer = map[string]string{
				"error":             "bad_verification_code",
				"error_description": "The code passed is incorrect or expired.",
				"error_uri":         "https://docs.github.com/",
			}
		}
		if r.Header.Get("Accept") == "application/json" {
			answerJSON(w, answer)
			return
		}
		form := url.Values{}
		for name, value := range answer {
			form.Set(name, value)
		}
		w.Header().Set("Content-Type", "application/x-www-form-urlencoded")
		_, _ = w.Write([]byte(form.Encode()))
	})
	mux.HandleFunc("GET /login/oauth/authorize", func(w http.ResponseWriter, r *http.Request) {
		//: GitHub's metadata names this issuer and announces RFC 9207's "iss".
		back := url.Values{
			"code": {"good"}, "state": {r.URL.Query().Get("state")}, "iss": {"http://" + r.Host + "/login/oauth"},
		}
		http.Redirect(w, r, r.URL.Query().Get("redirect_uri")+"?"+back.Encode(), http.StatusFound)
	})
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer github-access" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		answerJSON(w, map[string]any{"login": "octocat", "id": 583231})
	})
	server := httptest.NewServer(mux)
	tb.Cleanup(server.Close)
	return server
}
