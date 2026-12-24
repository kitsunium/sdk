package oidc

import (
	"net/url"
	"slices"
	"strings"
	"time"

	corenet "github.com/kitsunium/sdk/internal/core/net"
	coreoidc "github.com/kitsunium/sdk/internal/core/security/oidc"
	"github.com/kitsunium/sdk/internal/core/security/secret"
	coretoken "github.com/kitsunium/sdk/internal/core/security/token"
	"github.com/kitsunium/sdk/internal/kernel/clock"
	svctoken "github.com/kitsunium/sdk/internal/service/security/token"
)

const (
	// DefaultKeyRefreshWindow is the least time between two fetches of the key
	// set when a config leaves KeyRefreshWindow at zero.
	DefaultKeyRefreshWindow time.Duration = 30 * time.Second
	// MinKeyRefreshWindow is the smallest window accepted: below it, a stream of
	// tokens naming unknown keys becomes a stream of requests to the provider.
	MinKeyRefreshWindow time.Duration = time.Second
	// MaxKeyRefreshWindow is the largest: past it, a rotated key stays unknown
	// for longer than a user waits.
	MaxKeyRefreshWindow time.Duration = time.Hour
	// scopeOpenID is what makes an OAuth 2.0 request an OpenID Connect one.
	scopeOpenID string = "openid"
)

// Config is one client registered with one identity provider. Discover and
// NewProvider take it by value and copy what it points at, so that nothing the
// caller does afterwards changes a provider. The zero value of every optional
// field is its safest setting.
type Config struct {
	// Issuer is the provider's identifier, compared byte for byte with the
	// discovery document, the ID token and the authorization response. It must
	// be https, or http on a loopback host; prefer 127.0.0.1 to localhost, which
	// relies on name resolution. It comes from the operator, never from a client:
	// whoever chooses it chooses who may sign in.
	Issuer string
	// ClientID is the identifier the provider registered. For a client that only
	// verifies tokens it is the audience they must name, which the operator picks.
	ClientID string
	// ClientSecret authenticates the client. Zero means a public client, which
	// PKCE alone protects.
	ClientSecret secret.Value
	// RedirectURL is where the provider sends the browser back, exactly as
	// registered: https, or http on a loopback host (RFC 8252 §7.3), with no
	// query. Its path belongs to this provider alone: Flow.Finish refuses a
	// callback that arrived anywhere else. Empty means a client that signs nobody
	// in: it uses ClientCredentials, or verifies the tokens it is handed.
	RedirectURL string
	// Scopes are the scopes requested. "openid" asks for an ID token; without
	// it this is a plain OAuth 2.0 client. At least one is required when
	// RedirectURL is set.
	Scopes []string
	// ClientAuth is how the client authenticates at the token endpoint. The
	// zero value takes it from discovery.
	ClientAuth coreoidc.ClientAuth
	// SigningAlgorithm is the one algorithm an ID token may be signed with. The
	// zero value means RS256, the OpenID Connect default. It is never read from
	// the token, and only a public-key algorithm is accepted.
	SigningAlgorithm coretoken.Algorithm
	// EndpointOrigins lists the origins, besides the issuer's own, that the
	// discovery document may point at, such as "https://oauth2.example.com".
	EndpointOrigins []string
	// TrustedAudiences lists the audiences, besides ClientID, an ID token may
	// carry. A token naming another one is refused.
	TrustedAudiences []string
	// AuthParams are extra authorization parameters, such as "prompt" or
	// "login_hint". A parameter this client sets or relies on is refused. They are
	// requests, which the browser can remove: an application that depends on
	// "prompt", "acr_values" or Google's "hd" must check the claim that answers it
	// (auth_time, acr, hd) in the verified ID token, and refuse a token without
	// it: an absent claim means the request was not honoured.
	AuthParams url.Values
	// RequireResponseIssuer refuses a callback without the "iss" parameter of RFC
	// 9207. It is always required from a provider whose metadata announces it;
	// set this for one that sends it and does not say so, or whose endpoints are
	// written by hand.
	RequireResponseIssuer bool
	// AllowMissingNonce accepts an ID token with no nonce, for a provider that
	// does not return it. One carrying the wrong nonce is refused all the same.
	AllowMissingNonce bool
	// Leeway is the clock skew tolerated on exp, nbf and iat, at most five
	// minutes.
	Leeway time.Duration
	// KeyRefreshWindow is the least time between two fetches of the key set,
	// from one second to one hour. Zero means 30 seconds. After a fetch that
	// failed the wait is at most 30 seconds, whatever this says.
	KeyRefreshWindow time.Duration
	// Identity is the TLS identity of the calls to the provider: its roots for a
	// private authority. The zero value trusts the host's roots.
	Identity corenet.IdentityValue
	// Clock is the time source; nil means the system's.
	Clock clock.Clock
}

// normalise validates the config, fills its defaults in and copies its slices
// and its map, so nothing the caller keeps can change it.
func (c *Config) normalise() error {
	//: the issuer is an identifier, so it has no query and no fragment.
	if ierr := checkIssuer(c.Issuer); ierr != nil {
		//: ConfigInvalid or InsecureEndpoint.
		return ierr
	}
	//: every request names the client.
	if c.ClientID == "" {
		//: name the field.
		return configInvalid("ClientID", "it is empty")
	}
	//: where the browser comes back, and what it is asked to grant.
	if cerr := c.checkCodeFlow(); cerr != nil {
		//: ConfigInvalid or InsecureEndpoint.
		return cerr
	}
	//: the enum is closed.
	if !c.ClientAuth.Known() {
		//: name the field.
		return configInvalid("ClientAuth", "it is not a declared method")
	}
	//: a method was asked for and there is no secret to use it with.
	if c.ClientAuth != coreoidc.ClientAuthAuto && c.ClientSecret.IsZero() {
		//: name the field.
		return configInvalid("ClientSecret", "it is empty and ClientAuth names a method that needs it")
	}
	//: an authorization parameter must not undo what this client sets.
	if perr := checkAuthParams(c.AuthParams); perr != nil {
		//: ConfigInvalid, PlainPKCERefused or FlowUnsupported.
		return perr
	}
	c.Scopes = slices.Clone(c.Scopes)
	c.EndpointOrigins = slices.Clone(c.EndpointOrigins)
	c.TrustedAudiences = slices.Clone(c.TrustedAudiences)
	c.AuthParams = cloneValues(c.AuthParams)
	//: the durations, the algorithm and the clock.
	return c.withPolicy()
}

// checkCodeFlow validates what the authorization code flow needs, which a
// client with no redirect URL does without.
func (c *Config) checkCodeFlow() error {
	//: ClientCredentials only; every call of the code flow refuses it.
	if c.RedirectURL == "" && len(c.Scopes) == 0 {
		//: nothing to check.
		return nil
	}
	//: the scopes travel as one space-separated string.
	if serr := checkScopes(c.Scopes); serr != nil {
		//: name the field.
		return serr
	}
	//: scopes alone are what a client-credentials client may note down.
	if c.RedirectURL == "" {
		//: no address to check.
		return nil
	}
	//: the browser comes back here with a code in the URL.
	return checkRedirectURL(c.RedirectURL)
}

// withPolicy validates the verification policy and fills its defaults.
func (c *Config) withPolicy() error {
	//: a zero algorithm is the specification's default.
	if c.SigningAlgorithm == coretoken.AlgorithmUnknown {
		c.SigningAlgorithm = coretoken.AlgorithmRS256
	}
	//: HS256 would make the client secret a signing key, and PASETO is no JWT.
	if !verifiable(c.SigningAlgorithm) {
		//: name the field.
		return configInvalid("SigningAlgorithm", "it is not RS256, ES256 or EdDSA")
	}
	//: the bound the token verifier applies, reported under this field's name.
	if c.Leeway < 0 || c.Leeway > svctoken.MaxLeeway {
		//: name the field.
		return configInvalid("Leeway", "it is outside 0 to 5 minutes")
	}
	//: a zero window is the default, not "no window".
	if c.KeyRefreshWindow == 0 {
		c.KeyRefreshWindow = DefaultKeyRefreshWindow
	}
	//: a window outside the bounds protects nobody.
	if c.KeyRefreshWindow < MinKeyRefreshWindow || c.KeyRefreshWindow > MaxKeyRefreshWindow {
		//: name the field.
		return configInvalid("KeyRefreshWindow", "it is outside 1 second to 1 hour")
	}
	//: a nil clock is a working configuration.
	if c.Clock == nil {
		c.Clock = clock.System
	}
	//: complete.
	return nil
}

// wantsIDToken reports whether the configured scopes ask for an ID token.
func (c *Config) wantsIDToken() bool {
	//: OpenID Connect Core §3.1.2.1.
	return slices.Contains(c.Scopes, scopeOpenID)
}

// verifiable reports whether alg is one a published key can verify.
func verifiable(alg coretoken.Algorithm) bool {
	//: the asymmetric JOSE algorithms the token package verifies.
	return alg == coretoken.AlgorithmRS256 || alg == coretoken.AlgorithmES256 || alg == coretoken.AlgorithmEdDSA
}

// checkScopes refuses a scope list that would not survive being joined.
func checkScopes(scopes []string) error {
	//: a provider's default scope is not something to depend on unknowingly.
	if len(scopes) == 0 {
		//: name the field.
		return configInvalid("Scopes", "it is empty")
	}
	//: RFC 6749 §3.3: a space separates scopes, so none contains one.
	for _, scope := range scopes {
		//: one bad entry makes the whole request ambiguous.
		if !validScope(scope) {
			//: name the field, not the entry.
			return configInvalid("Scopes", "an entry is empty or holds a character RFC 6749 §3.3 excludes")
		}
	}
	//: usable.
	return nil
}

// validScope reports whether scope is an RFC 6749 §3.3 scope-token.
func validScope(scope string) bool {
	//: visible ASCII but the double quote and the backslash.
	return scope != "" && !strings.ContainsFunc(scope, func(r rune) bool {
		//: NQCHAR.
		return r <= ' ' || r > '~' || r == '"' || r == '\\'
	})
}

// authParamsOwned are the authorization parameters this client sets itself, or
// would have to act on: max_age demands an auth_time check, and a request
// object replaces every other parameter.
var authParamsOwned = map[string]struct{}{
	"client_id": {}, "redirect_uri": {}, "scope": {}, "state": {}, "nonce": {},
	"code_challenge": {}, "code_challenge_method": {}, "response_type": {},
	"max_age": {}, "request": {}, "request_uri": {}, "claims": {},
}

// checkAuthParams refuses an extra parameter that would change the flow.
func checkAuthParams(params url.Values) error {
	//: the two refusals with a name of their own come first.
	if slices.Contains(params["code_challenge_method"], "plain") {
		//: RFC 7636 §4.2.
		return coreoidc.PlainPKCERefused
	}
	//: anything but a code puts tokens in the browser's address bar.
	if slices.ContainsFunc(params["response_type"], func(kind string) bool { return kind != "code" }) ||
		slices.Contains(params["response_mode"], "fragment") {
		//: RFC 9700 §2.1.2.
		return coreoidc.FlowUnsupported
	}
	//: the rest is one rule.
	for name := range params {
		//: set twice, a parameter means whatever the provider reads first.
		if _, owned := authParamsOwned[name]; owned {
			//: the name is the caller's own text, not a secret.
			return configInvalid("AuthParams", "it sets a parameter this client owns")
		}
	}
	//: usable.
	return nil
}

// cloneValues copies params, value slices included.
func cloneValues(params url.Values) url.Values {
	copied := make(url.Values, len(params))
	//: one slice per name.
	for name, values := range params {
		copied[name] = slices.Clone(values)
	}
	//: the caller's map is not shared.
	return copied
}
