package oidc_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kitsunium/sdk/pkg/v1/crypto"
	"github.com/kitsunium/sdk/pkg/v1/security/oidc"
	"github.com/kitsunium/sdk/pkg/v1/security/secret"
	"github.com/kitsunium/sdk/pkg/v1/security/session"
)

// newStore returns the session store a sign-in needs.
func newStore(tb testing.TB) session.Store {
	tb.Helper()
	store, err := session.NewMemoryStore(session.Config{IdleTimeout: 30 * time.Minute, AbsoluteTimeout: 12 * time.Hour})
	if err != nil {
		tb.Fatalf("NewMemoryStore: %v", err)
	}
	return store
}

// newApplication is a small web application over flow: /login, /callback and a
// page that says who is signed in. It writes its own cookie, sealed by
// security/session.
func newApplication(tb testing.TB, flowOf func(redirectURL string) *oidc.Flow, store session.Store) *httptest.Server {
	tb.Helper()
	key, err := crypto.NewKey([]byte(strings.Repeat("k", crypto.KeyLen)))
	if err != nil {
		tb.Fatalf("NewKey: %v", err)
	}
	sealer, err := session.NewSealer(key, "sign-in")
	if err != nil {
		tb.Fatalf("NewSealer: %v", err)
	}
	remember := func(w http.ResponseWriter, id session.ID) {
		sealed, serr := sealer.Seal(id)
		if serr != nil {
			http.Error(w, "cookie", http.StatusInternalServerError)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: sealed, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
	}
	identifier := func(r *http.Request) session.ID {
		cookie, cerr := r.Cookie("sid")
		if cerr != nil {
			return session.ID{}
		}
		id, _ := sealer.Open(cookie.Value)
		return id
	}
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	tb.Cleanup(server.Close)
	flow := flowOf(server.URL + "/callback")
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) {
		start, serr := flow.Start(r.Context())
		if serr != nil {
			http.Error(w, "the sign-in failed", http.StatusBadGateway)
			return
		}
		remember(w, start.Session.ID())
		http.Redirect(w, r, start.URL, http.StatusFound)
	})
	mux.HandleFunc("GET /callback", func(w http.ResponseWriter, r *http.Request) {
		login, ferr := flow.Finish(r.Context(), identifier(r), r.URL.Query())
		if ferr != nil {
			http.Error(w, "the sign-in failed", http.StatusUnauthorized)
			return
		}
		signedIn, rerr := store.Regenerate(r.Context(), login.Session.ID(), login.Claims.Subject())
		if rerr != nil {
			http.Error(w, "the sign-in failed", http.StatusBadGateway)
			return
		}
		remember(w, signedIn.ID())
		http.Redirect(w, r, "/", http.StatusFound)
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		current, lerr := store.Load(r.Context(), identifier(r))
		if lerr != nil {
			http.Error(w, "nobody", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(current.Subject()))
	})
	return server
}

// browser is a client with a cookie jar of its own.
func browser(tb testing.TB) *http.Client {
	tb.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		tb.Fatalf("cookiejar.New: %v", err)
	}
	return &http.Client{Jar: jar}
}

// visit reads one page.
func visit(tb testing.TB, client *http.Client, address string) (status int, body string, final *url.URL) {
	tb.Helper()
	request, err := http.NewRequestWithContext(tb.Context(), http.MethodGet, address, http.NoBody)
	if err != nil {
		tb.Fatalf("NewRequest: %v", err)
	}
	response, err := client.Do(request)
	if err != nil {
		tb.Fatalf("Do: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	var text strings.Builder
	buffer := make([]byte, 512)
	for {
		n, rerr := response.Body.Read(buffer)
		text.Write(buffer[:n])
		if rerr != nil {
			return response.StatusCode, strings.TrimSpace(text.String()), response.Request.URL
		}
	}
}

// gitLabFlow is the client an application registers with a GitLab instance.
func gitLabFlow(t *testing.T, provider *gitLab, store session.Store) func(string) *oidc.Flow {
	t.Helper()
	return func(redirectURL string) *oidc.Flow {
		client, err := oidc.Discover(t.Context(), oidc.Config{
			Issuer: provider.server.URL, ClientID: "app", ClientSecret: secret.FromString("s3cret"),
			RedirectURL: redirectURL, Scopes: []string{"openid", "email"},
		})
		if err != nil {
			t.Fatalf("Discover: %v", err)
		}
		flow, err := oidc.NewFlow(client, store, oidc.FlowConfig{})
		if err != nil {
			t.Fatalf("NewFlow: %v", err)
		}
		return flow
	}
}

// TestConformanceGitLabSignsABrowserIn is the whole path over HTTP: /login, the
// provider, /callback, and a session that names the user.
func TestConformanceGitLabSignsABrowserIn(t *testing.T) {
	t.Parallel()
	provider, store := newGitLab(t), newStore(t)
	app := newApplication(t, gitLabFlow(t, provider, store), store)
	alice := browser(t)
	if status, body, final := visit(t, alice, app.URL+"/login"); status != http.StatusOK || body != "4242" || final.Path != "/" {
		t.Fatalf("/login ended on %s with %d %q, want / with 200 4242", final, status, body)
	}
	if status, _, _ := visit(t, browser(t), app.URL+"/"); status != http.StatusUnauthorized {
		t.Errorf("another browser is signed in: %d", status)
	}
}

// TestConformanceGitLabRefusesAForgedCallback plays the attacks a callback is
// exposed to, against the application and not the library: another browser's
// callback, and the same callback twice.
func TestConformanceGitLabRefusesAForgedCallback(t *testing.T) {
	t.Parallel()
	provider, store := newGitLab(t), newStore(t)
	app := newApplication(t, gitLabFlow(t, provider, store), store)

	//: the attacker signs in up to the callback, and keeps its address.
	attacker := browser(t)
	var stolen string
	attacker.CheckRedirect = func(request *http.Request, _ []*http.Request) error {
		if request.URL.Path == "/callback" {
			stolen = request.URL.String()
			return http.ErrUseLastResponse
		}
		return nil
	}
	visit(t, attacker, app.URL+"/login")
	if stolen == "" {
		t.Fatal("no callback was reached")
	}

	//: the victim follows it, with no sign-in of its own and then with one.
	victim := browser(t)
	victim.CheckRedirect = func(request *http.Request, _ []*http.Request) error {
		//: its own sign-in stays pending, so the forged state is what is refused.
		if request.URL.Path == "/callback" {
			return http.ErrUseLastResponse
		}
		return nil
	}
	for range 2 {
		if status, body, _ := visit(t, victim, stolen); status != http.StatusUnauthorized {
			t.Fatalf("the victim's browser was signed in as the attacker: %d %q", status, body)
		}
		visit(t, victim, app.URL+"/login")
	}
	if provider.tokenRequests != 0 {
		t.Errorf("a forged callback cost %d token requests", provider.tokenRequests)
	}

	//: a browser that finished its own sign-in cannot play the callback again.
	last := browser(t)
	var own string
	last.CheckRedirect = func(request *http.Request, _ []*http.Request) error {
		if request.URL.Path == "/callback" {
			own = request.URL.String()
		}
		return nil
	}
	visit(t, last, app.URL+"/login")
	before := provider.tokenRequests
	if status, _, _ := visit(t, last, own); status != http.StatusUnauthorized || provider.tokenRequests != before {
		t.Errorf("the replay answered %d after %d token requests", status, provider.tokenRequests-before)
	}
}

// TestConformanceGitLabClaims reads the claim GitLab adds.
func TestConformanceGitLabClaims(t *testing.T) {
	t.Parallel()
	provider, store := newGitLab(t), newStore(t)
	flow := gitLabFlow(t, provider, store)("https://app.example/callback")
	start, err := flow.Start(t.Context())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, start.URL, http.NoBody)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	_ = response.Body.Close()
	back, err := response.Location()
	if err != nil {
		t.Fatalf("Location: %v", err)
	}
	login, err := flow.Finish(t.Context(), start.Session.ID(), back.Query())
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	raw, _ := login.Claims.PrivateRaw("groups_direct")
	var groups []string
	if err := json.Unmarshal(raw, &groups); err != nil || !slices.Equal(groups, []string{"platform", "platform/security"}) {
		t.Errorf("groups_direct = %s (%v)", raw, err)
	}
	if strings.Contains(login.Tokens.Access.String(), "gitlab-access") {
		t.Error("the access token prints itself")
	}
}

// gitHubClient is the client an application registers with GitHub, whose
// endpoints it writes itself.
func gitHubClient(t *testing.T) *oidc.Provider {
	t.Helper()
	server := newGitHub(t)
	provider, err := oidc.NewProvider(oidc.Config{
		Issuer: server.URL, ClientID: "app", ClientSecret: secret.FromString("s3cret"),
		RedirectURL: "https://app.example/callback", Scopes: []string{"read:user", "user:email"},
		ClientAuth: oidc.ClientAuthPost,
	}, oidc.Endpoints{
		Authorization: server.URL + "/login/oauth/authorize",
		Token:         server.URL + "/login/oauth/access_token",
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	return provider
}

// TestConformanceGitHubReturnsAnAccessToken is the four gaps at once: no
// userinfo endpoint, no ID token, a form unless JSON is asked for, and scopes
// separated by commas.
func TestConformanceGitHubReturnsAnAccessToken(t *testing.T) {
	t.Parallel()
	provider := gitHubClient(t)
	flow, err := oidc.NewFlow(provider, newStore(t), oidc.FlowConfig{})
	if err != nil {
		t.Fatalf("NewFlow: %v", err)
	}
	start, err := flow.Start(t.Context())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	sent, err := url.Parse(start.URL)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if sent.Query().Has("nonce") {
		t.Error("a nonce was sent to a provider with no ID token to return it in")
	}
	login, err := flow.Finish(t.Context(), start.Session.ID(), url.Values{
		"code": {"good"}, "state": {sent.Query().Get("state")},
	})
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if login.Tokens.Access.RevealString() != "github-access" || !login.Claims.IsZero() || !login.Tokens.IDToken.IsZero() {
		t.Errorf("Finish = %v", login)
	}
	if !slices.Equal(login.Tokens.Scopes, []string{"read:user", "user:email"}) {
		t.Errorf("Scopes = %q", login.Tokens.Scopes)
	}
	if _, err := provider.UserInfo(t.Context(), login.Tokens.Access, "1"); !errors.Is(err, oidc.EndpointMissing) {
		t.Errorf("UserInfo err = %v, want EndpointMissing", err)
	}
}

// TestConformanceGitHubErrorsComeWithA200 pins the refusal GitHub dresses as a
// success, and that its free text goes nowhere.
func TestConformanceGitHubErrorsComeWithA200(t *testing.T) {
	t.Parallel()
	_, err := gitHubClient(t).Exchange(t.Context(), "used-code", oidc.NewCodeVerifier())
	if !errors.Is(err, oidc.ProviderRefused) {
		t.Fatalf("Exchange err = %v, want ProviderRefused", err)
	}
	if strings.Contains(err.Error(), "used-code") || strings.Contains(err.Error(), "incorrect or expired") {
		t.Errorf("the error repeats the provider: %v", err)
	}
}
