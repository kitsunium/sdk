package oidc_test

import (
	"context"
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

// newApplication serves the package example's handlers over TLS, which its
// cookies require. flowOf builds the flow once the address is known.
func newApplication(
	tb testing.TB, store session.Store, who func(context.Context, oidc.Login) (string, bool),
	flowOf func(redirectURL string) *oidc.Flow,
) *httptest.Server {
	tb.Helper()
	key, err := crypto.NewKey([]byte(strings.Repeat("k", crypto.KeyLen)))
	if err != nil {
		tb.Fatalf("NewKey: %v", err)
	}
	sealer, err := session.NewSealer(key, "sign-in")
	if err != nil {
		tb.Fatalf("NewSealer: %v", err)
	}
	mux := http.NewServeMux()
	server := httptest.NewTLSServer(mux)
	tb.Cleanup(server.Close)
	signIn{flow: flowOf(server.URL + "/callback"), store: store, sealer: sealer, who: who}.routes(mux)
	return server
}

// browser is a client of app with a cookie jar of its own.
func browser(tb testing.TB, app *httptest.Server) *http.Client {
	tb.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		tb.Fatalf("cookiejar.New: %v", err)
	}
	return &http.Client{Jar: jar, Transport: app.Client().Transport}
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

// TestConformanceGitHubActionsJobToken verifies a job's token alone: an issuer
// that publishes its keys and no other endpoint, no sign-in, no nonce, and the
// issuer's own claims as it signed them.
func TestConformanceGitHubActionsJobToken(t *testing.T) {
	t.Parallel()
	const audience = "https://deploy.example.com"
	issuer := newGitHubActions(t)
	gate, err := newJobGate(t.Context(), issuer.server.URL, audience,
		claim{"repository_id", "123456"}, claim{"ref", "refs/heads/main"}, claim{"event_name", "push"})
	if err != nil {
		t.Fatalf("newJobGate: %v", err)
	}
	if open, err := newJobGate(t.Context(), issuer.server.URL, audience); err == nil || open != nil {
		t.Errorf("a gate with no required claim = (%v, %v), want a refusal", open, err)
	}
	if got := gate.issuer.Endpoints(); got.Token != "" || got.Authorization != "" || got.Keys == "" {
		t.Errorf("Endpoints = %+v, want the keys alone", got)
	}
	handler := gate.admit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for name, tc := range map[string]struct {
		changes map[string]any
		want    int
	}{
		"the job":                              {nil, http.StatusNoContent},
		"another repository":                   {map[string]any{"repository_id": "999"}, http.StatusForbidden},
		"a tag named like the branch":          {map[string]any{"ref": "refs/tags/main", "ref_type": "tag"}, http.StatusForbidden},
		"the default branch, by another event": {map[string]any{"event_name": "pull_request_target"}, http.StatusForbidden},
		"no event":                             {map[string]any{"event_name": nil}, http.StatusForbidden},
		"another ref":                          {map[string]any{"ref": "refs/pull/7/merge"}, http.StatusForbidden},
		"a number for the repository":          {map[string]any{"repository_id": 123456}, http.StatusForbidden},
		"another server's token":               {map[string]any{"aud": "https://other.example"}, http.StatusUnauthorized},
		"another issuer":                       {map[string]any{"iss": "https://token.example"}, http.StatusUnauthorized},
		"an old token":                         {map[string]any{"exp": time.Now().Add(-time.Minute).Unix()}, http.StatusUnauthorized},
		"a sign-in's token":                    {map[string]any{"nonce": "n"}, http.StatusUnauthorized},
	} {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/deploy", http.NoBody)
		request.Header.Set("Authorization", "Bearer "+issuer.jobToken(audience, tc.changes))
		answer := httptest.NewRecorder()
		handler.ServeHTTP(answer, request)
		if answer.Code != tc.want {
			t.Errorf("%s: status = %d, want %d", name, answer.Code, tc.want)
		}
	}
	//: a scheme has no case (RFC 9110 §11.1), and no other one is taken.
	for scheme, want := range map[string]int{"bearer": http.StatusNoContent, "Basic": http.StatusUnauthorized} {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/deploy", http.NoBody)
		request.Header.Set("Authorization", scheme+" "+issuer.jobToken(audience, nil))
		answer := httptest.NewRecorder()
		handler.ServeHTTP(answer, request)
		if answer.Code != want {
			t.Errorf("the %s scheme: status = %d, want %d", scheme, answer.Code, want)
		}
	}
	if got := issuer.keyRequests.Load(); got != 1 {
		t.Errorf("the keys were fetched %d times, want 1", got)
	}

	raw := secret.FromString(issuer.jobToken(audience, nil))
	claims, err := gate.issuer.VerifyIDToken(t.Context(), raw, "")
	if err != nil {
		t.Fatalf("VerifyIDToken: %v", err)
	}
	if got, _ := claims.PrivateRaw("workflow_ref"); string(got) != `"octo/app/.github/workflows/deploy.yml@refs/heads/main"` {
		t.Errorf("workflow_ref = %s", got)
	}
	//: the setting is what accepts it, and nothing else does.
	strict, err := oidc.Discover(t.Context(), oidc.Config{Issuer: issuer.server.URL, ClientID: audience})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if _, err := strict.VerifyIDToken(t.Context(), raw, ""); !errors.Is(err, oidc.ParameterInvalid) {
		t.Errorf("without AllowMissingNonce: err = %v, want ParameterInvalid", err)
	}
	if _, err := strict.VerifyIDToken(t.Context(), raw, oidc.NewNonce()); !errors.Is(err, oidc.NonceMissing) {
		t.Errorf("without AllowMissingNonce: err = %v, want NonceMissing", err)
	}
}

// TestConformanceGitLabCIJobToken is the same with a GitLab instance, which
// issues its jobs' tokens under the issuer and the keys of its sign-ins.
func TestConformanceGitLabCIJobToken(t *testing.T) {
	t.Parallel()
	const audience = "https://deploy.example.com"
	provider := newGitLab(t)
	gate, err := newJobGate(t.Context(), provider.server.URL, audience,
		claim{"project_id", "42"}, claim{"ref_path", "refs/heads/main"}, claim{"pipeline_source", "push"})
	if err != nil {
		t.Fatalf("newJobGate: %v", err)
	}
	handler := gate.admit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	nested := strings.Repeat("group/", 40) + "app"
	for name, tc := range map[string]struct {
		changes map[string]any
		want    int
	}{
		"the job": {nil, http.StatusNoContent},
		"a tag named like the branch": {map[string]any{
			"ref_type": "tag", "ref_path": "refs/tags/main", "sub": "project_path:group/app:ref_type:tag:ref:main",
		}, http.StatusForbidden},
		"no ref_path": {map[string]any{"ref_path": nil}, http.StatusForbidden},
		"a fork's merge request, under the project's identifier": {map[string]any{
			"pipeline_source": "merge_request_event",
		}, http.StatusForbidden},
		"a fork's merge request, under its own": {map[string]any{
			"pipeline_source": "merge_request_event", "project_id": "77",
		}, http.StatusForbidden},
		"no event": {map[string]any{"pipeline_source": nil}, http.StatusForbidden},
		"a project deep in its groups": {map[string]any{
			"project_path": nested, "sub": "project_path:" + nested + ":ref_type:branch:ref:main",
		}, http.StatusNoContent},
	} {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/deploy", http.NoBody)
		request.Header.Set("Authorization", "Bearer "+provider.jobToken(audience, tc.changes))
		answer := httptest.NewRecorder()
		handler.ServeHTTP(answer, request)
		if answer.Code != tc.want {
			t.Errorf("%s: status = %d, want %d", name, answer.Code, tc.want)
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
	app := newApplication(t, store, byIDToken, gitLabFlow(t, provider, store))
	alice := browser(t, app)
	if status, body, final := visit(t, alice, app.URL+"/login"); status != http.StatusOK || body != provider.server.URL+"#4242" || final.Path != "/" {
		t.Fatalf("/login ended on %s with %d %q, want / with 200 and the issuer#4242", final, status, body)
	}
	if status, _, _ := visit(t, browser(t, app), app.URL+"/"); status != http.StatusUnauthorized {
		t.Errorf("another browser is signed in: %d", status)
	}
}

// stopAtProvider makes client start a sign-in and go no further.
func stopAtProvider(client *http.Client) {
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
}

// TestConformanceASignInUnderWayIsNobody pins what "signed in" means: a session
// with a subject. The one a sign-in starts with has none, and starting another
// sign-in leaves the open session alone.
func TestConformanceASignInUnderWayIsNobody(t *testing.T) {
	t.Parallel()
	provider, store := newGitLab(t), newStore(t)
	app := newApplication(t, store, byIDToken, gitLabFlow(t, provider, store))
	undecided := browser(t, app)
	stopAtProvider(undecided)
	visit(t, undecided, app.URL+"/login")
	if status, body, _ := visit(t, undecided, app.URL+"/"); status != http.StatusUnauthorized {
		t.Errorf("a browser that only started a sign-in is let in: %d %q", status, body)
	}
	alice := browser(t, app)
	_, before, _ := visit(t, alice, app.URL+"/login")
	stopAtProvider(alice)
	visit(t, alice, app.URL+"/login")
	if status, body, _ := visit(t, alice, app.URL+"/"); status != http.StatusOK || body != before {
		t.Errorf("starting another sign-in ended the open session: %d %q, want 200 %q", status, body, before)
	}
}

// TestConformanceGitLabRefusesAForgedCallback plays the attacks a callback is
// exposed to, against the application and not the library: another browser's
// callback, and the same callback twice.
func TestConformanceGitLabRefusesAForgedCallback(t *testing.T) {
	t.Parallel()
	provider, store := newGitLab(t), newStore(t)
	app := newApplication(t, store, byIDToken, gitLabFlow(t, provider, store))

	//: the attacker signs in up to the callback, and keeps its address.
	attacker := browser(t, app)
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
	victim := browser(t, app)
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
	last := browser(t, app)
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
	login, err := flow.Finish(t.Context(), start.Session.ID(), back)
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
		Issuer: server.URL + "/login/oauth", ClientID: "app", ClientSecret: secret.FromString("s3cret"),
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

// TestConformanceGitHubSignsABrowserIn drives the GitHub example whole: with no
// ID token, the user is the one GitHub's API names.
func TestConformanceGitHubSignsABrowserIn(t *testing.T) {
	t.Parallel()
	server, store := newGitHub(t), newStore(t)
	site := gitHubSite{web: server.URL, api: server.URL}
	flowOf := func(redirectURL string) *oidc.Flow {
		flow, err := site.flow("app", secret.FromString("s3cret"), redirectURL, store)
		if err != nil {
			t.Fatalf("flow: %v", err)
		}
		return flow
	}
	app := newApplication(t, store, site.who, flowOf)
	if status, body, _ := visit(t, browser(t, app), app.URL+"/login"); status != http.StatusOK || body != server.URL+"/login/oauth#583231" {
		t.Errorf("/login ended with %d %q, want 200 and the issuer#583231", status, body)
	}
	//: the same sign-in, read as if it had identified somebody by itself.
	careless := newApplication(t, store, byIDToken, flowOf)
	if status, body, _ := visit(t, browser(t, careless), careless.URL+"/login"); status != http.StatusUnauthorized {
		t.Errorf("a sign-in that identified nobody ended with %d %q", status, body)
	}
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
	login, err := flow.Finish(t.Context(), start.Session.ID(), &url.URL{Path: "/callback", RawQuery: url.Values{
		"code": {"good"}, "state": {sent.Query().Get("state")},
	}.Encode()})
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
