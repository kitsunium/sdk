package oidc

import (
	"crypto/subtle"
	"slices"

	coreoidc "github.com/kitsunium/sdk/internal/core/security/oidc"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

// pkceS256 is the only code challenge method this client sends (RFC 7636 §4.2).
const pkceS256 string = "S256"

// metadata is what this client reads from a discovery document.
type metadata struct {
	// endpoints is where the provider answers.
	endpoints coreoidc.EndpointsValue
	// authMethods are the token endpoint's client authentication methods, nil
	// when the document does not say.
	authMethods []string
	// returnsIssuer is RFC 9207's announcement.
	returnsIssuer bool
}

// readMetadata holds a discovery document to the configuration.
func readMetadata(cfg *Config, members document) (found metadata, err error) {
	issuer, ok := members.text("issuer")
	//: OpenID Connect Discovery §4.3: exactly the issuer asked for. No case is
	//: folded and no slash is forgiven.
	if !ok || !sameText(issuer, cfg.Issuer) {
		//: the other issuer's name is not quoted: it is its own text.
		return metadata{}, coreoidc.IssuerMismatch
	}
	//: a provider that cannot do what the configuration asks is refused now,
	//: not at the first login.
	if cerr := checkCapabilities(cfg, members); cerr != nil {
		//: propagate.
		return metadata{}, cerr
	}
	endpoints, eerr := readEndpoints(cfg, members)
	//: an address that is not https, or on an origin nobody listed.
	if eerr != nil {
		//: propagate.
		return metadata{}, eerr
	}
	methods, ok := members.texts("token_endpoint_auth_methods_supported")
	//: absent is legal; another type is not.
	if !ok {
		//: name the member.
		return metadata{}, metadataInvalid("token_endpoint_auth_methods_supported", "it is not a list of names")
	}
	//: everything this client reads.
	return metadata{
		endpoints: endpoints, authMethods: methods,
		returnsIssuer: members.flag("authorization_response_iss_parameter_supported"),
	}, nil
}

// checkCapabilities refuses a provider that announces it does not do S256, or
// does not sign with the configured algorithm. One that announces nothing is
// given the benefit of the doubt: GitHub does S256 and does not say so.
func checkCapabilities(cfg *Config, members document) error {
	methods, ok := members.texts("code_challenge_methods_supported")
	//: absent is legal; another type is not.
	if !ok {
		//: name the member.
		return metadataInvalid("code_challenge_methods_supported", "it is not a list of names")
	}
	//: only "plain" is left, and it is refused by its name.
	if methods != nil && !slices.Contains(methods, pkceS256) {
		//: RFC 7636 §4.2.
		return coreoidc.PlainPKCERefused
	}
	algorithms, ok := members.texts("id_token_signing_alg_values_supported")
	//: absent is judged leniently; another type is not.
	if !ok {
		//: name the member.
		return metadataInvalid("id_token_signing_alg_values_supported", "it is not a list of names")
	}
	//: the document never chooses the algorithm, it can only disagree.
	if cfg.wantsIDToken() && algorithms != nil && !slices.Contains(algorithms, cfg.SigningAlgorithm.String()) {
		//: every ID token would be refused later.
		return metadataInvalid("id_token_signing_alg_values_supported", "it lacks the configured algorithm")
	}
	//: compatible.
	return nil
}

// readEndpoints reads the four addresses this client uses.
func readEndpoints(cfg *Config, members document) (endpoints coreoidc.EndpointsValue, err error) {
	origins, oerr := allowedOrigins(cfg.Issuer, cfg.EndpointOrigins)
	//: an EndpointOrigins entry that is no origin.
	if oerr != nil {
		//: propagate.
		return coreoidc.EndpointsValue{}, oerr
	}
	//: one rule for the four of them.
	for _, entry := range [...]struct {
		member string
		into   *string
	}{
		{"authorization_endpoint", &endpoints.Authorization},
		{"token_endpoint", &endpoints.Token},
		{"userinfo_endpoint", &endpoints.UserInfo},
		{"jwks_uri", &endpoints.Keys},
	} {
		address, aerr := readAddress(members, entry.member, origins)
		//: the member is named.
		if aerr != nil {
			//: propagate.
			return coreoidc.EndpointsValue{}, aerr
		}
		*entry.into = address
	}
	//: absent members stay empty, and assemble judges what is needed.
	return endpoints, nil
}

// readAddress reads one endpoint member, empty when the document has none.
func readAddress(members document, member string, origins map[string]struct{}) (address string, err error) {
	address, ok := members.text(member)
	//: a number, an object.
	if !ok {
		//: name the member.
		return "", metadataInvalid(member, "it is not a string")
	}
	//: an endpoint the provider does not offer.
	if address == "" {
		//: judged by whoever needs it.
		return "", nil
	}
	parsed, perr := parseAddress(member, address)
	//: plain http has its own name; the rest is a malformed document.
	if perr != nil && errs.HasCode(perr, coreoidc.CodeInsecureEndpoint) {
		//: propagate.
		return "", perr
	}
	//: relative, opaque, with credentials or a fragment.
	if perr != nil {
		//: name the member.
		return "", metadataInvalid(member, "it is not an absolute URL")
	}
	//: a document may not send a client secret to an origin nobody named.
	if _, allowed := origins[originOf(parsed)]; !allowed {
		//: the member tells which origin to go and read.
		return "", metadataInvalid(member, "its origin is neither the issuer's nor in EndpointOrigins")
	}
	//: usable.
	return address, nil
}

// sameText compares two strings in time that depends on their length alone.
func sameText(left, right string) bool {
	//: crypto/subtle answers 0 at once for two lengths.
	return subtle.ConstantTimeCompare([]byte(left), []byte(right)) == 1
}
