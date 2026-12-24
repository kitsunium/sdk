package oidc_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	corenet "github.com/kitsunium/sdk/internal/core/net"
	coreoidc "github.com/kitsunium/sdk/internal/core/security/oidc"
	"github.com/kitsunium/sdk/internal/core/security/secret"
	coretoken "github.com/kitsunium/sdk/internal/core/security/token"
	"github.com/kitsunium/sdk/internal/kernel/errs"
	"github.com/kitsunium/sdk/internal/service/security/oidc"
)

// TestDiscoverReadsTheEndpoints pins the ordinary case.
func TestDiscoverReadsTheEndpoints(t *testing.T) {
	t.Parallel()
	fake := newFakeProvider(t)
	want := coreoidc.EndpointsValue{
		Authorization: fake.issuer() + "/authorize", Token: fake.issuer() + "/token",
		UserInfo: fake.issuer() + "/userinfo", Keys: fake.issuer() + "/keys",
	}
	if got := fake.discover(t).Endpoints(); got != want {
		t.Errorf("Endpoints() = %+v, want %+v", got, want)
	}
	if fake.count("/keys") != 0 {
		t.Error("the key set was fetched before any token needed it")
	}
}

// TestDiscoverRefusesTheDocument holds the document to the configuration.
func TestDiscoverRefusesTheDocument(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		member string
		value  any
		want   errs.Code
	}{
		"another issuer":               {"issuer", "https://evil.example", coreoidc.CodeIssuerMismatch},
		"no issuer":                    {"issuer", nil, coreoidc.CodeIssuerMismatch},
		"an issuer that is no string":  {"issuer", 1, coreoidc.CodeIssuerMismatch},
		"no token endpoint":            {"token_endpoint", nil, coreoidc.CodeEndpointMissing},
		"no authorization endpoint":    {"authorization_endpoint", nil, coreoidc.CodeEndpointMissing},
		"no key set":                   {"jwks_uri", nil, coreoidc.CodeEndpointMissing},
		"an http endpoint":             {"token_endpoint", "http://idp.example/token", coreoidc.CodeInsecureEndpoint},
		"an endpoint elsewhere":        {"token_endpoint", "https://evil.example/token", coreoidc.CodeMetadataInvalid},
		"keys elsewhere":               {"jwks_uri", "https://evil.example/keys", coreoidc.CodeMetadataInvalid},
		"a relative endpoint":          {"token_endpoint", "/token", coreoidc.CodeMetadataInvalid},
		"an endpoint with a password":  {"token_endpoint", "https://u:p@idp.example/token", coreoidc.CodeMetadataInvalid},
		"an endpoint that is a number": {"userinfo_endpoint", 7, coreoidc.CodeMetadataInvalid},
		"plain PKCE only":              {"code_challenge_methods_supported", []string{"plain"}, coreoidc.CodePlainPKCERefused},
		"PKCE methods of another type": {"code_challenge_methods_supported", "S256", coreoidc.CodeMetadataInvalid},
		"another signing algorithm":    {"id_token_signing_alg_values_supported", []string{"PS256"}, coreoidc.CodeMetadataInvalid},
		"algorithms of another type":   {"id_token_signing_alg_values_supported", 1, coreoidc.CodeMetadataInvalid},
		"no usable authentication": {
			"token_endpoint_auth_methods_supported", []string{"private_key_jwt"}, coreoidc.CodeMetadataInvalid,
		},
		"authentication of another type": {
			"token_endpoint_auth_methods_supported", "client_secret_basic", coreoidc.CodeMetadataInvalid,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeProvider(t)
			fake.discovery[tc.member] = tc.value
			provider, err := oidc.Discover(t.Context(), fake.config())
			if !errs.HasCode(err, tc.want) || provider != nil {
				t.Errorf("Discover = (%v, %v), want code %v", provider, err, tc.want)
			}
		})
	}
}

// TestDiscoverRefusesTheTransport covers what the document came through:
// another origin, a page, too many bytes.
func TestDiscoverRefusesTheTransport(t *testing.T) {
	t.Parallel()
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("the redirect to another origin was followed")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(elsewhere.Close)
	for name, tc := range map[string]struct {
		answer http.HandlerFunc
		want   errs.Code
	}{
		"a redirect to another origin": {func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, elsewhere.URL+r.URL.Path, http.StatusFound)
		}, corenet.CodeRequestDenied},
		"a page": {func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("<html></html>"))
		}, coreoidc.CodeMetadataInvalid},
		"a JSON null": {func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("null"))
		}, coreoidc.CodeMetadataInvalid},
		"a repeated issuer": {func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"issuer":"https://a.example","issuer":"https://b.example"}`))
		}, coreoidc.CodeMetadataInvalid},
		"more than a mebibyte": {func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"pad":"` + strings.Repeat("a", 1<<20) + `"}`))
		}, corenet.CodeResponseTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeProvider(t)
			fake.handlers["/.well-known/openid-configuration"] = tc.answer
			if _, err := oidc.Discover(t.Context(), fake.config()); !errs.HasCode(err, tc.want) {
				t.Errorf("Discover err = %v, want code %v", err, tc.want)
			}
		})
	}
}

// TestDiscoverFollowsARedirectOnItsOwnOrigin is the control of the refusal
// above: the client does follow one, and refuses the origin, not the redirect.
func TestDiscoverFollowsARedirectOnItsOwnOrigin(t *testing.T) {
	t.Parallel()
	fake := newFakeProvider(t)
	fake.handlers["/.well-known/openid-configuration"] = func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/moved", http.StatusFound)
	}
	fake.handlers["/moved"] = func(w http.ResponseWriter, _ *http.Request) {
		fake.writeJSON(w, http.StatusOK, fake.document())
	}
	fake.discover(t)
}

// TestAListedOriginIsAccepted is the control of "an endpoint elsewhere": a
// provider that spreads its endpoints works once the caller names the origin.
func TestAListedOriginIsAccepted(t *testing.T) {
	t.Parallel()
	fake := newFakeProvider(t)
	fake.discovery["token_endpoint"] = "https://tokens.example/token"
	provider := fake.discover(t, func(cfg *oidc.Config) {
		cfg.EndpointOrigins = []string{"https://TOKENS.example:443"}
	})
	if got := provider.Endpoints().Token; got != "https://tokens.example/token" {
		t.Errorf("Token = %q", got)
	}
}

// TestConfigRefusals holds every setting: each row is one mistake, and none
// reaches the network.
func TestConfigRefusals(t *testing.T) {
	t.Parallel()
	params := func(name, value string) func(*oidc.Config) {
		return func(cfg *oidc.Config) { cfg.AuthParams = url.Values{name: {value}} }
	}
	for name, tc := range map[string]struct {
		change func(*oidc.Config)
		want   errs.Code
	}{
		"no issuer":              {func(c *oidc.Config) { c.Issuer = "" }, coreoidc.CodeConfigInvalid},
		"a relative issuer":      {func(c *oidc.Config) { c.Issuer = "idp.example" }, coreoidc.CodeConfigInvalid},
		"an http issuer":         {func(c *oidc.Config) { c.Issuer = "http://idp.example" }, coreoidc.CodeInsecureEndpoint},
		"a loopback look-alike":  {func(c *oidc.Config) { c.Issuer = "http://localhost.example" }, coreoidc.CodeInsecureEndpoint},
		"an ftp issuer":          {func(c *oidc.Config) { c.Issuer = "ftp://idp.example" }, coreoidc.CodeInsecureEndpoint},
		"an issuer with a query": {func(c *oidc.Config) { c.Issuer += "?tenant=1" }, coreoidc.CodeConfigInvalid},
		"an issuer with a fragment": {
			func(c *oidc.Config) { c.Issuer += "#" }, coreoidc.CodeConfigInvalid,
		},
		"an issuer with credentials": {
			func(c *oidc.Config) { c.Issuer = "https://user:planted@idp.example" }, coreoidc.CodeConfigInvalid,
		},
		"no client id":         {func(c *oidc.Config) { c.ClientID = "" }, coreoidc.CodeConfigInvalid},
		"an http redirect URL": {func(c *oidc.Config) { c.RedirectURL = "http://app.example/cb" }, coreoidc.CodeInsecureEndpoint},
		"a redirect URL with a query": {
			func(c *oidc.Config) { c.RedirectURL = "https://app.example/cb?provider=a" }, coreoidc.CodeConfigInvalid,
		},
		"a redirect URL with an empty query": {
			func(c *oidc.Config) { c.RedirectURL = "https://app.example/cb?" }, coreoidc.CodeConfigInvalid,
		},
		"no scope":          {func(c *oidc.Config) { c.Scopes = nil }, coreoidc.CodeConfigInvalid},
		"two scopes in one": {func(c *oidc.Config) { c.Scopes = []string{"openid email"} }, coreoidc.CodeConfigInvalid},
		"HS256":             {func(c *oidc.Config) { c.SigningAlgorithm = coretoken.AlgorithmHS256 }, coreoidc.CodeConfigInvalid},
		"PASETO":            {func(c *oidc.Config) { c.SigningAlgorithm = coretoken.AlgorithmPasetoV4Public }, coreoidc.CodeConfigInvalid},
		"an unknown client authentication": {
			func(c *oidc.Config) { c.ClientAuth = 9 }, coreoidc.CodeConfigInvalid,
		},
		"basic with no secret": {func(c *oidc.Config) {
			c.ClientAuth, c.ClientSecret = coreoidc.ClientAuthBasic, secret.Value{}
		}, coreoidc.CodeConfigInvalid},
		"six minutes of leeway":      {func(c *oidc.Config) { c.Leeway = 6 * time.Minute }, coreoidc.CodeConfigInvalid},
		"a negative leeway":          {func(c *oidc.Config) { c.Leeway = -1 }, coreoidc.CodeConfigInvalid},
		"a one-nanosecond window":    {func(c *oidc.Config) { c.KeyRefreshWindow = 1 }, coreoidc.CodeConfigInvalid},
		"an origin with a path":      {func(c *oidc.Config) { c.EndpointOrigins = []string{"https://a.example/x"} }, coreoidc.CodeConfigInvalid},
		"an http origin":             {func(c *oidc.Config) { c.EndpointOrigins = []string{"http://a.example"} }, coreoidc.CodeInsecureEndpoint},
		"plain PKCE":                 {params("code_challenge_method", "plain"), coreoidc.CodePlainPKCERefused},
		"the implicit flow":          {params("response_type", "id_token token"), coreoidc.CodeFlowUnsupported},
		"the hybrid flow":            {params("response_type", "code id_token"), coreoidc.CodeFlowUnsupported},
		"tokens in the fragment":     {params("response_mode", "fragment"), coreoidc.CodeFlowUnsupported},
		"a state of its own":         {params("state", "fixed"), coreoidc.CodeConfigInvalid},
		"a request object":           {params("request", "x"), coreoidc.CodeConfigInvalid},
		"max_age, never enforced":    {params("max_age", "60"), coreoidc.CodeConfigInvalid},
		"the code response type too": {params("response_type", "code"), coreoidc.CodeConfigInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeProvider(t)
			_, err := oidc.Discover(t.Context(), fake.config(tc.change))
			if !errs.HasCode(err, tc.want) {
				t.Errorf("Discover err = %v, want code %v", err, tc.want)
			}
			noLeak(t, err)
			//: the listed origins are read with the document; the rest before it.
			if !strings.Contains(name, "origin") && fake.count("") != 0 {
				t.Error("a request was made under a configuration that cannot work")
			}
		})
	}
}

// TestNewProviderHoldsItsEndpoints covers the endpoints written by hand.
func TestNewProviderHoldsItsEndpoints(t *testing.T) {
	t.Parallel()
	fake := newFakeProvider(t)
	good := coreoidc.EndpointsValue{
		Authorization: "https://idp.example/authorize", Token: "https://tokens.example/token",
		Keys: "https://idp.example/keys",
	}
	if _, err := oidc.NewProvider(fake.config(), good); err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	for name, tc := range map[string]struct {
		change func(*coreoidc.EndpointsValue)
		want   errs.Code
	}{
		"no token endpoint":     {func(e *coreoidc.EndpointsValue) { e.Token = "" }, coreoidc.CodeEndpointMissing},
		"no key set":            {func(e *coreoidc.EndpointsValue) { e.Keys = "" }, coreoidc.CodeEndpointMissing},
		"an http token address": {func(e *coreoidc.EndpointsValue) { e.Token = "http://idp.example/t" }, coreoidc.CodeInsecureEndpoint},
		"a state in the authorization address": {
			func(e *coreoidc.EndpointsValue) { e.Authorization += "?state=fixed" }, coreoidc.CodeMetadataInvalid,
		},
	} {
		endpoints := good
		tc.change(&endpoints)
		if _, err := oidc.NewProvider(fake.config(), endpoints); !errs.HasCode(err, tc.want) {
			t.Errorf("%s: err = %v, want code %v", name, err, tc.want)
		}
	}
}
