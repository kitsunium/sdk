// Package oidc is an OpenID Connect client: it signs a browser in with GitLab,
// GitHub, or any provider that speaks the authorization code flow, and it
// verifies what comes back. It is stdlib-only and builds on the SDK's own token,
// session and HTTP client packages.
//
//	provider, err := oidc.Discover(ctx, oidc.Config{
//	    Issuer:       "https://gitlab.com",
//	    ClientID:     id,
//	    ClientSecret: secret.FromString(password),
//	    RedirectURL:  "https://app.example.com/callback",
//	    Scopes:       []string{"openid", "email"},
//	})
//	flow, err := oidc.NewFlow(provider, store, oidc.FlowConfig{})
//
//	// GET /login: seal start.Session.ID() into a cookie, redirect to start.URL
//	start, err := flow.Start(ctx)
//
//	// GET /callback: id is the identifier the cookie held
//	login, err := flow.Finish(ctx, id, r.URL.Query())
//	session, err := store.Regenerate(ctx, login.Session.ID(), login.Claims.Subject())
//
// The store and the sealer that turns an identifier into a cookie value are
// pkg/v1/security/session's; this package writes no cookie. The package example
// shows both handlers whole.
//
// # What a sign-in is checked for
//
// [Flow].Finish refuses, before any request: a callback whose state is not this
// browser's, compared in constant time; one played twice; one that repeats a
// parameter, came too late, or names another issuer (RFC 9207). Then the code
// is exchanged with its PKCE verifier, always S256, and the ID token is held to
// OpenID Connect Core §3.1.3.7: signature, issuer, audience and authorized
// party, expiry, issue time, subject, nonce.
//
// The signing algorithm is Config.SigningAlgorithm, RS256 by default, and
// never the token's own claim: an HS256 token keyed by the provider's public
// key is refused, and so is an unsecured one. HS256 cannot be configured.
//
// The provider's keys are cached for as long as its Cache-Control allows, at
// most a day. A token naming a key the cache lacks refreshes it, at most once
// per Config.KeyRefreshWindow.
//
// # What is refused by name
//
// An http address outside a loopback host is [InsecureEndpoint]; the "plain"
// PKCE method, configured or the only one a provider advertises, is
// [PlainPKCERefused]; the implicit and hybrid flows are [FlowUnsupported].
//
// # GitHub
//
// A GitHub OAuth application gives no ID token: request its scopes without
// "openid", set [ClientAuthPost], and Login.Claims stays zero. The access token
// then reads GitHub's own API, which is where the user's identity comes from.
// Its comma-separated scopes and its errors sent with a 200 are handled.
//
// # What it does not promise
//
//   - No revocation. A verified ID token says who signed in, once; what keeps
//     them signed in, and ends it, is the session (ADR 0042, ADR 0045).
//   - No refresh. A refresh token is returned and never used.
//   - No replay protection outside a [Flow]. Provider.Exchange and
//     VerifyIDToken check what they are given; remembering the state and the
//     nonce, and forgetting them once used, is then the caller's.
//   - No at_hash check, and no signed or encrypted userinfo.
//   - No second look at the discovery document: an endpoint that moves is seen
//     by the next [Discover].
//
// Every token and the client secret are values of pkg/v1/security/secret, and
// no error carries a code, a token, a claim or a provider's free text.
package oidc
