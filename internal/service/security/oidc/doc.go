// Package oidc is an OpenID Connect client: the relying party's half of the
// authorization code flow, with PKCE S256 and nothing else.
//
// A Provider is one identity provider seen by one client. Discover reads its
// published metadata, NewProvider takes endpoints written by hand. It builds
// the authorization URL, exchanges the code, verifies the ID token against a
// cached key set, reads userinfo, and asks for a client-credentials token.
//
// A Flow is a Provider with a session store: it keeps the state, the nonce and
// the code verifier on the server, bound to the browser's session, and consumes
// them once. A web application wants a Flow; a Provider alone leaves state,
// nonce and replay to its caller.
package oidc
