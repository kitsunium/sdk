package oidc

import (
	"maps"
	"net/url"
	"strings"

	"github.com/kitsunium/sdk/internal/core/security/secret"
)

// AuthCodeURL returns the address to send the browser to (RFC 6749 §4.1.1),
// with the S256 challenge of verifier (RFC 7636 §4.3).
//
// state and nonce must be fresh and unguessable: NewState and NewNonce make
// them. The nonce is required when "openid" is requested and must be empty
// otherwise. Keeping the three values, and refusing a callback that does not
// match them, is the caller's job; a Flow does it.
func (p *Provider) AuthCodeURL(state, nonce string, verifier secret.Value) (address string, err error) {
	//: a client-credentials client has nowhere for the browser to come back to.
	if p.cfg.RedirectURL == "" {
		//: name the field.
		return "", configInvalid("RedirectURL", "it is empty, so there is no authorization code flow")
	}
	//: RFC 6749 §10.10.
	if serr := checkUnguessable("state", state); serr != nil {
		//: propagate.
		return "", serr
	}
	//: a verifier the provider would refuse only at the exchange.
	if verr := checkVerifier(verifier.RevealString()); verr != nil {
		//: propagate.
		return "", verr
	}
	query := cloneValues(p.cfg.AuthParams)
	//: OpenID Connect Core §3.1.2.1: the nonce binds the ID token.
	if p.cfg.wantsIDToken() {
		//: sent even to a provider that will not return it.
		if nerr := checkUnguessable("nonce", nonce); nerr != nil {
			//: propagate.
			return "", nerr
		}
		query.Set("nonce", nonce)
	} else if nonce != "" {
		//: a nonce with no ID token to carry it back protects nothing.
		return "", parameterInvalid("nonce", "it is set and the openid scope is not requested")
	}
	query.Set("response_type", "code")
	query.Set("client_id", p.cfg.ClientID)
	query.Set("redirect_uri", p.cfg.RedirectURL)
	query.Set("scope", strings.Join(p.cfg.Scopes, " "))
	query.Set("state", state)
	query.Set("code_challenge", challengeOf(verifier.RevealString()))
	query.Set("code_challenge_method", pkceS256)
	//: the address may carry a query of its own, which stays (RFC 6749 §3.1).
	return withQuery(p.endpoints.Authorization, query)
}

// withQuery adds query to the address's own.
func withQuery(address string, query url.Values) (full string, err error) {
	parsed, perr := url.Parse(address)
	//: unreachable once the address was checked; still typed.
	if perr != nil {
		//: the member only.
		return "", metadataInvalid("authorization_endpoint", "it is not usable")
	}
	merged := parsed.Query()
	//: no name is in both: checkAuthorizationQuery refused the reserved ones.
	maps.Copy(merged, query)
	parsed.RawQuery = merged.Encode()
	//: the browser's destination.
	return parsed.String(), nil
}
