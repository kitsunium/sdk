package oidc

// EndpointsValue is where a provider answers. An empty field is an endpoint the
// provider does not offer.
type EndpointsValue struct {
	// Authorization is where the browser is sent (RFC 6749 §3.1).
	Authorization string
	// Token is where a code is exchanged (RFC 6749 §3.2).
	Token string
	// UserInfo serves claims about the signed-in user (OpenID Connect Core
	// §5.3). GitHub publishes none.
	UserInfo string
	// Keys is the JWK Set the ID tokens are verified against (jwks_uri).
	Keys string
}
