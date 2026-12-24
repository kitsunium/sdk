# ADR 0270 — An OpenID Connect client is a relying party and nothing else

- **Status**: Proposed on 2026-12-24 — implemented in the same change (`internal/service/security/oidc`, `pkg/v1/security/oidc`), for the owner to accept or refuse before it merges; revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2026-12-24
- **Deciders**: kitsunium maintainers
- **Area**: security
- **Need**: decision
- **Related**: [ADR 0042](0042-sdk-token-domain.md) (verification, and no revocation), [ADR 0045](0045-sdk-session-domain.md) (the session a sign-in opens), [ADR 0269](0269-rs256-has-a-verifier-and-an-issuer-each-with-one-key-type.md) (RS256), [ADR 0029](0029-sdk-net-domain.md) (the HTTP client), [ADR 0102](0102-a-document-somebody-else-wrote-is-decoded-one-way-or-not-at-all.md) (documents somebody else wrote)

## Context

An application that signs its users in with GitLab, GitHub or a company's
provider had the pieces here and not the protocol: `security/token` verifies a
JWT, `security/session` opens a session. What lies between is a list of checks
that all look optional until one is missing: the `state`, the nonce, PKCE, the
issuer, the audience, the key the token names. Each consumer writing them again
is each consumer forgetting a different one (kitsunium/sdk#865).

## Decision

1. **`security/oidc` is a relying party.** It runs the authorization code flow
   (OpenID Connect Core §3.1), reads the metadata document (Discovery §4), and
   verifies ID tokens (Core §3.1.3.7). It also runs the client-credentials grant
   (RFC 6749 §4.4), which shares the token request. It is not a provider.

2. **PKCE is always S256** (RFC 7636 §4.2). There is no setting. `plain` is
   refused by name, configured or advertised alone, and so are the implicit and
   hybrid flows (RFC 9700 §2.1.2): `PlainPKCERefused`, `FlowUnsupported`.

3. **The algorithm is configured**, RS256 by default, ES256 or EdDSA otherwise.
   The token's header is compared with it (RFC 8725 §3.1). HS256 cannot be
   configured: Core §3.1.3.7 would key it with the client secret, and the
   published RSA key would become a candidate secret.

4. **Addresses are https**, except on a loopback host (RFC 8252 §7.3, which is
   what a test and a development provider use). The document must name exactly
   the configured issuer (Discovery §4.3). Its endpoints must be on the issuer's
   origin, or on one `Config.EndpointOrigins` lists; a redirect to another origin
   is refused; a request that carries a code or a secret follows none. A response
   is at most 1 MiB.

5. **Keys are cached and refreshed on demand** (Core §10.1.1). The lifetime is the
   response's `max-age`, an hour when it says nothing, at most a day. A `kid` the
   cache lacks refreshes it at most once per `Config.KeyRefreshWindow`, 30 seconds
   by default, whether the fetch succeeds or not: a stream of invented `kid`s must
   not become a stream of requests to the provider. After a fetch that failed the
   wait is at most 30 seconds, however long the window and whether a set is held
   or not: until one succeeds, a rotated key is refused. An expired set verifies nothing. A key is selected by
   its `kid`, so a provider without one is refused, by that name.

6. **`Flow` owns the replay.** A state compared by the application is a state
   compared once in ten. `Flow.Start` stores the state, the nonce and the verifier
   in an anonymous session of `security/session`. `Flow.Finish` compares the state
   in constant time, consumes the sign-in with `Store.Regenerate`, which the store
   makes atomic, and only then makes a request. A second callback finds no
   session. A wrong state consumes nothing, so that a link to the callback cannot
   cancel somebody's sign-in. The issuer parameter of RFC 9207 is compared when it
   is there, and required when the provider announces it or
   `Config.RequireResponseIssuer` says so.

   `Finish` takes the address the browser came back to, not its query alone, and
   refuses one whose path is not `Config.RedirectURL`'s. That setting has no query,
   since two that differed by it alone would pass for one. An application with
   several providers gives each a redirect URL and a `Flow` of its own, chosen by
   the route (RFC 9700 §4.4.2.2). There is no type that groups flows: the router
   already does it.

7. **The nonce is required** (Core §3.1.3.7 step 11). `Config.AllowMissingNonce`
   accepts a token without one, for a provider that drops it; a wrong nonce is
   refused under either setting. GitHub's metadata lists no `nonce` claim.

8. **A user is an issuer and a subject.** A subject is unique at one provider only
   (Core §5.7). `Login.Identity` returns `issuer#subject`, which is unambiguous
   because an issuer has no fragment, and false when no ID token identified
   anybody. It is what the session is bound to, and a browser is signed in when
   its session has a subject, not when it has a session.

9. **An OAuth 2.0 provider without OpenID Connect works**: without `openid` in the
   scopes there is no nonce, no ID token is required, and `Login.Claims` is zero.
   GitHub's OAuth applications are this case. Two of its habits are read by
   everyone's rules: an `error` member is a refusal whatever the status, and
   scopes granted with commas are split when no requested scope holds one.

10. **Verification serves alone.** A client with no redirect URL needs no token
    endpoint when the issuer publishes keys: GitHub Actions publishes nothing else.
    `Config.ClientID` is then the audience the operator picked,
    `Config.AllowMissingNonce` says that no sign-in asked for the token, and the
    issuer's own claims are read with `PrivateRaw`, uninterpreted. There is no
    second verifier type: the checks are the same, and so must their code be. One
    differs: the 255 characters of Core §2 bound the subject of a sign-in, which is
    stored, and not that of a token verified with no nonce, which GitLab builds
    from a project path and a ref. The token's own size, 64 KiB, bounds that one.
    Which claims a job must have is documentation and an example, not a setting:
    GitLab's `ref` does not tell a tag from a branch, and `ref_path` does. The
    example requires the project, the ref and the event, each by equality: a
    project and a branch do not say that somebody pushed to it.

11. **Nothing secret is printable.** Tokens, the client secret and the verifier are
    `secret.Value`. An error names a field or a rule. A provider's error code is
    repeated when it is one of the registered ones and is `other` otherwise; its
    `error_description` is never read into an error. A failure of the standard
    library's HTTP client becomes `CallFailed` without its text, which can quote an
    address the provider sent.

## Consequences

- An application writes two handlers and two cookies: one for the sign-in under
  way, one for the session of a signed-in user. The package examples are those
  handlers whole, for a provider with ID tokens and for GitHub, and the
  conformance tests run them.
- An application behind something that strips a path prefix passes `Finish` the
  public address, rebuilt from the path it received.
- Every `Flow.Start` creates a session: the store's `Sweeper` has to be run.
- A refused connection and an untrusted certificate read alike, as `CallFailed`.
  The operator finds the cause at the network, not in the error.
- `security/oidc` depends on `security/session`, `security/token`,
  `security/secret` and the HTTP client; none of them depends on it.
- An ID token still cannot be revoked (ADR 0042). What ends a user's access is
  the session.
- A provider that spreads its endpoints over several origins needs
  `Config.EndpointOrigins`. That is one more line to write, and the error names
  the rule.
- The CI seat of the framework keeps its own RS256 verification and its own key
  document reader. Moving it onto `token.NewRS256Verifier` is a follow-up of ADR
  0269, not of this change.

## Breaking changes

None: the package is new, and its codes take the free range `0.2.39`.

## Alternatives considered

- **`Provider` alone, with the state left to the caller.** It is what most
  libraries offer and what #865 first described. The methods exist, for a caller
  with a store of its own. But the replay and the browser binding are where
  relying parties fail (RFC 9700 §4.7), and the SDK already owns the store.
- **A verifier type of its own for CI job tokens, with fields for the repository
  and the ref.** The claims are each issuer's, they change without the SDK, and a
  field that is silently empty reads as a match.
- **A second cookie holding the state, sealed.** It binds the browser and cannot be
  consumed: a stateless value is valid until it expires.
- **Choosing the algorithm from the metadata.** The document is fetched over the
  network, and its list may hold `HS256` or `none`.
- **Accepting any https endpoint the document names.** The issuer is what the
  operator reviewed. A document altered to move only `token_endpoint` would
  receive the client secret.
- **Serving an expired key set while the provider is down.** It keeps sign-ins
  working through an outage, and keeps a withdrawn key working too.
- **A dependency** (`golang.org/x/oauth2` and an OpenID Connect library). The SDK's
  published modules are stdlib-only.

## Deferred

- The refresh grant, `at_hash` (Core §3.1.3.8, optional in the code flow), signed
  userinfo, `max_age` with `auth_time`, `private_key_jwt`, mutual TLS, logout.
  Reserved parameters that would only work with them are refused in
  `Config.AuthParams` rather than ignored.

## References

- OpenID Connect Core 1.0 §3.1, §5.3.2, §10.1.1, §15.1; OpenID Connect Discovery
  1.0 §4
- RFC 6749, RFC 7517, RFC 7518, RFC 7519, RFC 7636, RFC 8252, RFC 8414, RFC 8725,
  RFC 9207, RFC 9700
- kitsunium/sdk#865, kitsunium/sdk#1717
