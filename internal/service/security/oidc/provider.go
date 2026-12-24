package oidc

import (
	"context"
	"net/url"
	"slices"
	"strings"

	coreoidc "github.com/kitsunium/sdk/internal/core/security/oidc"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

// wellKnownPath is appended to the issuer (OpenID Connect Discovery §4).
const wellKnownPath string = "/.well-known/openid-configuration"

// Provider is one identity provider seen by one client. It is safe for
// concurrent use.
type Provider struct {
	// cfg is the validated configuration, copied from the caller's.
	cfg Config
	// endpoints is where the provider answers.
	endpoints coreoidc.EndpointsValue
	// auth is the resolved client authentication, never ClientAuthAuto.
	auth coreoidc.ClientAuth
	// calls is how the provider is reached.
	calls transport
	// keys verifies ID tokens; nil when the provider publishes no key set.
	keys *keyCache
	// returnsIssuer says the provider announced RFC 9207's "iss", which makes
	// its absence from a callback a refusal.
	returnsIssuer bool
}

// Discover reads the issuer's metadata (OpenID Connect Discovery §4) and
// returns the provider it describes.
//
// The document must name exactly cfg.Issuer, and every endpoint must be https
// on the issuer's origin or on one cfg.EndpointOrigins lists. It is read once:
// an endpoint that moves is seen by the next call to Discover.
func Discover(ctx context.Context, cfg Config) (provider *Provider, err error) {
	calls, perr := prepare(&cfg)
	//: nothing is fetched under a configuration that cannot work.
	if perr != nil {
		//: propagate.
		return nil, perr
	}
	members, _, ferr := calls.fetchDocument(ctx, strings.TrimSuffix(cfg.Issuer, "/")+wellKnownPath, "openid-configuration")
	//: a redirect to another origin is refused by the client.
	if ferr != nil {
		//: propagate.
		return nil, ferr
	}
	found, merr := readMetadata(&cfg, members)
	//: another issuer, a missing member, an address nobody listed.
	if merr != nil {
		//: propagate.
		return nil, merr
	}
	auth, aerr := resolveAuth(&cfg, found.authMethods)
	//: no method in common.
	if aerr != nil {
		//: propagate.
		return nil, aerr
	}
	//: assembled as NewProvider assembles one.
	return assemble(&cfg, calls, found.endpoints, auth, found.returnsIssuer)
}

// NewProvider returns a provider whose endpoints the caller wrote, for one that
// publishes no metadata. Nothing is fetched.
//
// The endpoints may be on any origin, since the caller chose them, and must be
// https all the same.
func NewProvider(cfg Config, endpoints coreoidc.EndpointsValue) (provider *Provider, err error) {
	calls, perr := prepare(&cfg)
	//: the configuration is held to the same rules.
	if perr != nil {
		//: propagate.
		return nil, perr
	}
	//: an absent endpoint is judged by assemble; a present one must be usable.
	for _, entry := range [...]struct{ field, address string }{
		{"Endpoints.Authorization", endpoints.Authorization},
		{"Endpoints.Token", endpoints.Token},
		{"Endpoints.UserInfo", endpoints.UserInfo},
		{"Endpoints.Keys", endpoints.Keys},
	} {
		//: empty means the provider does not offer it.
		if entry.address == "" {
			continue
		}
		//: ConfigInvalid or InsecureEndpoint.
		if _, aerr := parseAddress(entry.field, entry.address); aerr != nil {
			//: propagate.
			return nil, aerr
		}
	}
	auth, aerr := resolveAuth(&cfg, nil)
	//: a method without a secret.
	if aerr != nil {
		//: propagate.
		return nil, aerr
	}
	//: no metadata announced RFC 9207 support.
	return assemble(&cfg, calls, endpoints, auth, false)
}

// Endpoints returns where the provider answers.
func (p *Provider) Endpoints() coreoidc.EndpointsValue {
	//: a value: the caller's copy is its own.
	return p.endpoints
}

// prepare validates cfg, in place, and builds the clients its provider is
// called through.
func prepare(cfg *Config) (calls transport, err error) {
	//: the first field that cannot work.
	if nerr := cfg.normalise(); nerr != nil {
		//: propagate.
		return transport{}, nerr
	}
	//: both clients under the configured identity.
	return newTransport(cfg.Identity)
}

// assemble checks that the endpoints cover what the configuration asks for, and
// builds the provider.
func assemble(cfg *Config, calls transport, endpoints coreoidc.EndpointsValue, auth coreoidc.ClientAuth, returnsIssuer bool) (provider *Provider, err error) {
	//: the code flow ends at the token endpoint. A client with no redirect URL may
	//: do without it when there are keys: it verifies tokens it is handed, and
	//: an issuer of CI job tokens has no other endpoint.
	if endpoints.Token == "" && (cfg.RedirectURL != "" || endpoints.Keys == "") {
		//: name the endpoint.
		return nil, endpointMissing("token")
	}
	//: a redirect URL announces the authorization code flow.
	if cfg.RedirectURL != "" {
		//: the browser needs somewhere to go.
		if endpoints.Authorization == "" {
			//: name the endpoint.
			return nil, endpointMissing("authorization")
		}
		//: a parameter fixed in the address would be sent twice.
		if qerr := checkAuthorizationQuery(endpoints.Authorization); qerr != nil {
			//: propagate.
			return nil, qerr
		}
	}
	//: an ID token nobody can verify is not worth asking for.
	if cfg.wantsIDToken() && endpoints.Keys == "" {
		//: name the endpoint.
		return nil, endpointMissing("keys")
	}
	built := &Provider{cfg: *cfg, endpoints: endpoints, auth: auth, calls: calls, returnsIssuer: returnsIssuer}
	//: a key set is fetched by the first verification, not here.
	if endpoints.Keys != "" {
		built.keys = newKeyCache(&built.cfg, calls, endpoints.Keys)
	}
	//: ready.
	return built, nil
}

// checkAuthorizationQuery refuses an authorization endpoint whose own query
// names a parameter this client sets.
func checkAuthorizationQuery(endpoint string) error {
	parsed, err := url.Parse(endpoint)
	//: unreachable once the address was checked; still typed.
	if err != nil {
		//: the member only.
		return metadataInvalid("authorization_endpoint", "it is not usable")
	}
	//: RFC 6749 §3.1 lets the address carry a query, and forbids repeats.
	for name := range parsed.Query() {
		//: which of the two a provider reads is its business.
		if _, owned := authParamsOwned[name]; owned {
			//: the member only.
			return metadataInvalid("authorization_endpoint", "its query sets a parameter this client owns")
		}
	}
	//: usable.
	return nil
}

// resolveAuth settles how the client authenticates, from the configuration and
// the methods the provider announces, if any.
func resolveAuth(cfg *Config, announced []string) (auth coreoidc.ClientAuth, err error) {
	//: a public client has nothing to send but its identifier.
	if cfg.ClientSecret.IsZero() {
		//: in the body, beside the code.
		return coreoidc.ClientAuthPost, nil
	}
	//: the caller knows better than a document.
	if cfg.ClientAuth != coreoidc.ClientAuthAuto {
		//: as configured.
		return cfg.ClientAuth, nil
	}
	//: silence means client_secret_basic (OpenID Connect Discovery §3).
	if len(announced) == 0 || slices.Contains(announced, coreoidc.ClientAuthBasic.String()) {
		//: the header, which fewer things log.
		return coreoidc.ClientAuthBasic, nil
	}
	//: the other method a secret can be sent with.
	if slices.Contains(announced, coreoidc.ClientAuthPost.String()) {
		//: the body.
		return coreoidc.ClientAuthPost, nil
	}
	//: private_key_jwt, tls_client_auth: not this client's.
	return 0, metadataInvalid("token_endpoint_auth_methods_supported", "it offers no method this client has")
}

// endpointMissing is EndpointMissing naming the endpoint.
func endpointMissing(endpoint string) error {
	//: a fixed word, not an address.
	return errs.Wrap(coreoidc.EndpointMissing, errs.WrapParams{}, errs.String("endpoint", endpoint))
}
