package oidc_test

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	corenet "github.com/kitsunium/sdk/internal/core/net"
	coreoidc "github.com/kitsunium/sdk/internal/core/security/oidc"
	"github.com/kitsunium/sdk/internal/core/security/secret"
	"github.com/kitsunium/sdk/internal/kernel/errs"
	"github.com/kitsunium/sdk/internal/service/security/oidc"
)

// TestAuthCodeURLCarriesS256 pins the authorization request, the challenge
// recomputed here rather than read back.
func TestAuthCodeURLCarriesS256(t *testing.T) {
	t.Parallel()
	fake := newFakeProvider(t)
	fake.discovery["authorization_endpoint"] = fake.issuer() + "/authorize?tenant=1"
	provider := fake.discover(t, func(cfg *oidc.Config) {
		cfg.AuthParams = url.Values{"prompt": {"login"}}
	})
	state, nonce, verifier := oidc.NewState(), oidc.NewNonce(), oidc.NewCodeVerifier()
	address, err := provider.AuthCodeURL(state, nonce, verifier)
	if err != nil {
		t.Fatalf("AuthCodeURL: %v", err)
	}
	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	digest := sha256.Sum256(verifier.Reveal())
	want := url.Values{
		"tenant": {"1"}, "prompt": {"login"}, "response_type": {"code"}, "client_id": {clientID},
		"redirect_uri": {redirectURL}, "scope": {"openid email"}, "state": {state}, "nonce": {nonce},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(digest[:])}, "code_challenge_method": {"S256"},
	}
	if got := parsed.Query(); got.Encode() != want.Encode() {
		t.Errorf("query = %v, want %v", got, want)
	}
}

// TestAuthCodeURLRefusesGuessableValues holds the three values a caller
// supplies.
func TestAuthCodeURLRefusesGuessableValues(t *testing.T) {
	t.Parallel()
	fake := newFakeProvider(t)
	provider := fake.discover(t)
	good, verifier := oidc.NewState(), oidc.NewCodeVerifier()
	for name, tc := range map[string]struct {
		state, nonce string
		verifier     secret.Value
	}{
		"no state":                {"", good, verifier},
		"a short state":           {"abc", good, verifier},
		"no nonce":                {good, "", verifier},
		"no verifier":             {good, good, secret.Value{}},
		"a short verifier":        {good, good, secret.FromString("planted-short")},
		"a verifier with a space": {good, good, secret.FromString(verifier.RevealString() + " planted")},
	} {
		_, err := provider.AuthCodeURL(tc.state, tc.nonce, tc.verifier)
		if !errs.HasCode(err, coreoidc.CodeParameterInvalid) {
			t.Errorf("%s: err = %v, want ParameterInvalid", name, err)
		}
		noLeak(t, err)
	}
	plain := fake.discover(t, func(cfg *oidc.Config) { cfg.Scopes = []string{"email"} })
	if _, err := plain.AuthCodeURL(good, good, verifier); !errs.HasCode(err, coreoidc.CodeParameterInvalid) {
		t.Errorf("a nonce with no ID token: err = %v, want ParameterInvalid", err)
	}
	if oidc.NewState() == oidc.NewState() || oidc.NewNonce() == oidc.NewNonce() {
		t.Error("two values are equal")
	}
}

// TestExchangeSendsTheCodeOnce pins the request and the answer.
func TestExchangeSendsTheCodeOnce(t *testing.T) {
	t.Parallel()
	fake := newFakeProvider(t)
	provider := fake.discover(t)
	verifier := oidc.NewCodeVerifier()
	tokens, err := provider.Exchange(t.Context(), plantedCode, verifier)
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if tokens.Access.RevealString() != plantedAccess || tokens.Refresh.RevealString() != plantedRefresh {
		t.Error("the tokens are not the provider's")
	}
	if !slices.Equal(tokens.Scopes, []string{"openid", "email"}) || !tokens.Expiry.Equal(epoch.Add(time.Hour)) {
		t.Errorf("Scopes = %v, Expiry = %v", tokens.Scopes, tokens.Expiry)
	}
	want := url.Values{
		"grant_type": {"authorization_code"}, "code": {plantedCode},
		"redirect_uri": {redirectURL}, "code_verifier": {verifier.RevealString()},
	}
	if fake.lastForm.Encode() != want.Encode() {
		t.Errorf("form = %v, want %v", fake.lastForm, want)
	}
	if fake.lastHeader.Get("Accept") != "application/json" {
		t.Errorf("Accept = %q", fake.lastHeader.Get("Accept"))
	}
}

// TestClientAuthentication covers where the credentials go, by configuration
// and by discovery.
func TestClientAuthentication(t *testing.T) {
	t.Parallel()
	const id, password = "client:1", "s3cret/+%"
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(id)+":"+url.QueryEscape(password)))
	for name, tc := range map[string]struct {
		announced  []string
		auth       coreoidc.ClientAuth
		public     bool
		header     string
		formSecret string
		formID     string
	}{
		"silence means basic":  {header: basic},
		"both means basic":     {announced: []string{"client_secret_post", "client_secret_basic"}, header: basic},
		"post when it is all":  {announced: []string{"client_secret_post"}, formSecret: password, formID: id},
		"configured post wins": {auth: coreoidc.ClientAuthPost, formSecret: password, formID: id},
		"a public client":      {public: true, formID: id},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeProvider(t)
			if tc.announced != nil {
				fake.discovery["token_endpoint_auth_methods_supported"] = tc.announced
			}
			provider := fake.discover(t, func(cfg *oidc.Config) {
				cfg.ClientID, cfg.ClientSecret, cfg.ClientAuth = id, secret.FromString(password), tc.auth
				if tc.public {
					cfg.ClientSecret = secret.Value{}
				}
			})
			if _, err := provider.Exchange(t.Context(), plantedCode, oidc.NewCodeVerifier()); err != nil {
				t.Fatalf("Exchange: %v", err)
			}
			if got := fake.lastHeader.Get("Authorization"); got != tc.header {
				t.Errorf("Authorization = %q, want %q", got, tc.header)
			}
			if fake.lastForm.Get("client_secret") != tc.formSecret || fake.lastForm.Get("client_id") != tc.formID {
				t.Errorf("form = %v", fake.lastForm)
			}
		})
	}
}

// TestExchangeRefusals covers the answers that are no success, and that none of
// them shows what was sent or received.
func TestExchangeRefusals(t *testing.T) {
	t.Parallel()
	answer := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}
	}
	for name, tc := range map[string]struct {
		handler http.HandlerFunc
		want    errs.Code
		field   string
	}{
		"RFC 6749's refusal": {
			answer(400, `{"error":"invalid_grant","error_description":"planted-code is used"}`),
			coreoidc.CodeProviderRefused, "invalid_grant",
		},
		"an error with a 200": {
			answer(200, `{"error":"bad_verification_code","error_description":"planted"}`),
			coreoidc.CodeProviderRefused, "bad_verification_code",
		},
		"an error nobody registered": {
			answer(400, `{"error":"planted-code"}`), coreoidc.CodeProviderRefused, "other",
		},
		"a form": {
			answer(200, "access_token=planted-access-token&token_type=bearer"), coreoidc.CodeResponseInvalid, "",
		},
		"no access token": {answer(200, `{"token_type":"bearer"}`), coreoidc.CodeResponseInvalid, ""},
		"a MAC token": {
			answer(200, `{"access_token":"planted-access-token","token_type":"mac"}`), coreoidc.CodeResponseInvalid, "",
		},
		"a refresh token that is a number": {
			answer(200, `{"access_token":"planted-access-token","token_type":"bearer","refresh_token":1}`),
			coreoidc.CodeResponseInvalid, "",
		},
		"a negative lifetime": {
			answer(200, `{"access_token":"planted-access-token","token_type":"bearer","expires_in":-1}`),
			coreoidc.CodeResponseInvalid, "",
		},
		"a redirect": {func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
		}, corenet.CodeTooManyRedirects, ""},
		"a redirect to an address nobody can parse": {func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			w.Header().Set("Location", "https://[bad?code="+r.PostForm.Get("code"))
			w.WriteHeader(http.StatusFound)
		}, corenet.CodeCallFailed, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeProvider(t)
			provider := fake.discover(t)
			fake.set(func() { fake.handlers["/token"] = tc.handler })
			tokens, err := provider.Exchange(t.Context(), plantedCode, oidc.NewCodeVerifier())
			if !errs.HasCode(err, tc.want) || !tokens.Access.IsZero() {
				t.Fatalf("Exchange = (%v, %v), want code %v", tokens, err, tc.want)
			}
			noLeak(t, err)
			if tc.field != "" && !hasField(err, "provider_error", tc.field) {
				t.Errorf("fields = %v, want provider_error=%s", errs.FieldsOf(err), tc.field)
			}
			if fake.count("/elsewhere") != 0 {
				t.Error("a request carrying a code followed a redirect")
			}
		})
	}
}

// TestExchangeRefusesBeforeARequest covers the arguments.
func TestExchangeRefusesBeforeARequest(t *testing.T) {
	t.Parallel()
	fake := newFakeProvider(t)
	provider := fake.discover(t)
	if _, err := provider.Exchange(t.Context(), "", oidc.NewCodeVerifier()); !errs.HasCode(err, coreoidc.CodeParameterInvalid) {
		t.Errorf("no code: err = %v", err)
	}
	if _, err := provider.Exchange(t.Context(), plantedCode, secret.Value{}); !errs.HasCode(err, coreoidc.CodeParameterInvalid) {
		t.Errorf("no verifier: err = %v", err)
	}
	if fake.count("/token") != 0 {
		t.Error("a request was made")
	}
}

// TestClientCredentials covers the grant with no user: a client with no
// redirect URL, and the scopes it asks for.
func TestClientCredentials(t *testing.T) {
	t.Parallel()
	fake := newFakeProvider(t)
	machine := func(cfg *oidc.Config) { cfg.RedirectURL, cfg.Scopes = "", nil }
	provider := fake.discover(t, machine)
	tokens, err := provider.ClientCredentials(t.Context(), "read", "write")
	if err != nil || tokens.Access.RevealString() != plantedAccess {
		t.Fatalf("ClientCredentials = (%v, %v)", tokens, err)
	}
	if got := fake.lastForm.Encode(); got != "grant_type=client_credentials&scope=read+write" {
		t.Errorf("form = %q", got)
	}
	if _, err := provider.ClientCredentials(t.Context(), "read write"); !errs.HasCode(err, coreoidc.CodeParameterInvalid) {
		t.Errorf("two scopes in one: err = %v", err)
	}
	if _, err := provider.AuthCodeURL(oidc.NewState(), "", oidc.NewCodeVerifier()); !errs.HasCode(err, coreoidc.CodeConfigInvalid) {
		t.Errorf("AuthCodeURL with no redirect URL: err = %v", err)
	}
	if _, err := provider.Exchange(t.Context(), plantedCode, oidc.NewCodeVerifier()); !errs.HasCode(err, coreoidc.CodeConfigInvalid) {
		t.Errorf("Exchange with no redirect URL: err = %v", err)
	}
	public := fake.discover(t, machine, func(cfg *oidc.Config) { cfg.ClientSecret = secret.Value{} })
	if _, err := public.ClientCredentials(t.Context()); !errs.HasCode(err, coreoidc.CodeConfigInvalid) {
		t.Errorf("a public client: err = %v", err)
	}
}

// TestUserInfo covers the subject rule of OpenID Connect Core §5.3.2.
func TestUserInfo(t *testing.T) {
	t.Parallel()
	fake := newFakeProvider(t)
	provider := fake.discover(t)
	access := secret.FromString(plantedAccess)
	claims, err := provider.UserInfo(t.Context(), access, "alice")
	if err != nil {
		t.Fatalf("UserInfo: %v", err)
	}
	if email, _ := claims.PrivateRaw("email"); string(email) != `"alice@example.com"` || claims.Issuer() != "" {
		t.Errorf("email = %s, issuer = %q", email, claims.Issuer())
	}
	for name, tc := range map[string]struct {
		access  secret.Value
		subject string
		want    errs.Code
	}{
		"somebody else":   {access, "bob", coreoidc.CodeSubjectMismatch},
		"no subject":      {access, "", coreoidc.CodeParameterInvalid},
		"no access token": {secret.Value{}, "alice", coreoidc.CodeParameterInvalid},
	} {
		claims, err := provider.UserInfo(t.Context(), tc.access, tc.subject)
		if !errs.HasCode(err, tc.want) || !claims.IsZero() {
			t.Errorf("%s: UserInfo = (%v, %v), want code %v", name, claims, err, tc.want)
		}
	}
	if _, err := provider.UserInfo(t.Context(), secret.FromString("planted-other"), "alice"); err == nil {
		t.Error("a refused access token was accepted")
	} else {
		noLeak(t, err)
	}
}

// hasField reports whether err carries key=value.
func hasField(err error, key, value string) bool {
	return slices.ContainsFunc(errs.FieldsOf(err), func(field errs.FieldValue) bool {
		return field.Key() == key && field.StringValue() == value
	})
}
