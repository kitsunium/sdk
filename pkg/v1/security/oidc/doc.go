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
//	login, err := flow.Finish(ctx, id, r.URL)
//	user, ok := login.Identity() // the issuer and the subject; false: nobody
//	session, err := store.Regenerate(ctx, login.Session.ID(), user)
//
// The store and the sealer that turns an identifier into a cookie value are
// pkg/v1/security/session's; this package writes no cookie. The package example
// shows the handlers whole.
//
// # Who is signed in
//
// A browser is signed in when its session's Subject is not empty. A session that
// merely loads proves nothing: every [Flow].Start creates an anonymous one. Give
// the sign-in under way a short-lived cookie of its own, so that starting one
// leaves the open session alone, and destroy that session once the new one is
// bound.
//
// Store a user under Login.Identity, never under the subject alone: a subject is
// unique at one provider, and two providers may use the same one. An "email"
// claim identifies nobody unless "email_verified" is true, and then only as far
// as the provider is trusted to have checked it.
//
// Every Start creates a session. Run the store's session.Sweeper on a schedule,
// or sign-ins nobody finishes accumulate.
//
// # Several providers
//
// Build one [Provider] and one [Flow] for each, with a Config.RedirectURL whose
// path is its own and which has no query, such as /callback/gitlab and
// /callback/github. The route that was called chooses the Flow; the session never
// does. [Flow].Finish refuses a callback that arrived at another path than its
// RedirectURL's.
//
// Behind a proxy that removes a path prefix, or http.StripPrefix, the request's
// URL is not the address the browser used: pass Finish the public one. Rebuild it
// from the path that was RECEIVED, by putting the prefix back in front. Copying it
// from the RedirectURL would compare that setting with itself, and check nothing.
//
// Set Config.RequireResponseIssuer for a provider that sends the "iss" parameter
// of RFC 9207 without announcing it. One that announces it is always held to it.
//
// Config.Issuer comes from the operator, never from a client: whoever chooses the
// issuer chooses who may sign in.
//
// # What a sign-in is checked for
//
// [Flow].Finish refuses, before any request: a callback whose state is not this
// browser's, compared in constant time; one played twice; one that arrived at
// another path, repeats a parameter, came too late, or names another issuer (RFC
// 9207). Then the code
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
// per Config.KeyRefreshWindow; a failed fetch is tried again after 30 seconds at
// the latest. A key is selected by its "kid": a
// provider that publishes keys or signs tokens without one is refused.
//
// Config.AuthParams are requests, and the browser can remove them. An application
// that depends on "prompt", "acr_values" or Google's "hd" checks the claim that
// answers it (auth_time, acr, hd) itself, and refuses when it is ABSENT as when it
// has another value: a token without it says the request was not honoured.
//
// # What is refused by name
//
// An http address outside a loopback host is [InsecureEndpoint], and 127.0.0.1 is
// better than localhost, which relies on name resolution; the "plain"
// PKCE method, configured or the only one a provider advertises, is
// [PlainPKCERefused]; the implicit and hybrid flows are [FlowUnsupported].
//
// # GitHub
//
// A GitHub OAuth application gives no ID token: request its scopes without
// "openid", set [ClientAuthPost], and Login.Claims stays zero: Login.Identity
// reports false. The access token then reads GitHub's own API, and the numeric
// "id" of its /user answer is the user's identity. The GitHub example does it.
// Its comma-separated scopes and its errors sent with a 200 are handled.
//
// # Tokens of a CI job
//
// A server can verify the token a GitHub Actions or GitLab CI job presents to it,
// with no sign-in and no client registered anywhere:
//
//	issuer, err := oidc.Discover(ctx, oidc.Config{
//	    Issuer:            "https://token.actions.githubusercontent.com",
//	    ClientID:          "https://deploy.example.com", // the audience the job asked for
//	    AllowMissingNonce: true,                         // no sign-in, no nonce
//	})
//	claims, err := issuer.VerifyIDToken(ctx, presented, "")
//	repository, ok := claims.PrivateRaw("repository_id")
//
// Pick an audience no other server uses, or it can replay the token here. A
// verified token proves which job is asking and nothing more: anybody can run a
// job on these issuers, so an application that compares nothing else lets
// everybody in. Compare three claims, by equality, and refuse a token that lacks
// one: the project, the ref and the event. A project and a branch are not enough:
// other events than a push start jobs that carry the main branch as their ref,
// some of them at the request of people who may not push to it.
//
// The two issuers name their claims differently:
//
//   - GitHub: "repository_id", "ref", which is fully qualified, such as
//     refs/heads/main, and "event_name", such as push.
//   - GitLab: "project_id", "ref_path" and "pipeline_source", such as push. Its
//     "ref" is the short name alone, which a tag can share with a branch.
//
// Compare numeric identifiers rather than names, which can be given up and taken
// again. In a GitLab merge request pipeline "ref_path" is the source branch's,
// and the project "project_id" names, the source or the target, depends on the
// GitLab version: only the event tells such a pipeline from a push.
//
// The subject of such a token may be longer than the 255 characters a sign-in's
// is held to: GitLab writes the project's path and the ref in it.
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
