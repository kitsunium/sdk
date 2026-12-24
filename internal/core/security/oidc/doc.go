// Package oidc declares the vocabulary of the OpenID Connect client: the
// refusals a caller matches on (range 0.2.39.*), how a client authenticates at
// the token endpoint, which endpoints a provider offers, and the tokens an
// exchange returns.
//
// The client itself is internal/service/security/oidc. There is no port here:
// a relying party does not swap implementations of OpenID Connect, it changes
// provider, and a provider is a value (ADR 0270).
package oidc
