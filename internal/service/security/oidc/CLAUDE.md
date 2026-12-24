# internal/service/security/oidc — the OpenID Connect client

Implements ADR 0270:
discovery, the authorization code flow with PKCE S256, ID token verification, the
key cache, userinfo, client credentials, and `Flow`, which ties a sign-in to a
browser session.

| File | Holds | Reference |
|---|---|---|
| `config.go` | `Config`, its defaults and refusals | OpenID Connect Core §3.1.2.1 |
| `address.go` | https rule, loopback, origins | RFC 8252 §7.3, §8.3 |
| `transport.go` | The two HTTP clients, body bound, timeouts | ADR 0029 |
| `document.go` | One strict way to read a provider's JSON | ADR 0102 |
| `metadata.go`, `provider.go` | `Discover`, `NewProvider` | Discovery §4.3, RFC 8414 §3.3 |
| `random.go` | State, nonce, verifier, S256 | RFC 7636 §4, RFC 6749 §10.10 |
| `authorize.go` | `AuthCodeURL` | Core §3.1.2.1 |
| `exchange.go` | `Exchange`, `ClientCredentials` | RFC 6749 §4.1.3, §4.4, §5 |
| `keys.go` | The JWK Set cache | Core §10.1.1 |
| `idtoken.go` | `VerifyIDToken` | Core §3.1.3.7 |
| `userinfo.go` | `UserInfo` | Core §5.3.2 |
| `flow.go`, `flow_config.go` | `Flow`: start, finish, consume once | RFC 9700 §4.7, RFC 9207 |
| `refusal.go` | Every wrapped error | ADR 0042 |

## Constraints

- **The algorithm is `Config.SigningAlgorithm`.** The token's header is compared
  with it by `security/token`, never read to choose. HS256 is not configurable: its
  key would be the client secret, and confusion would have somewhere to go.
- **A request that carries a code or a secret follows no redirect.** Documents
  follow three, on their own origin.
- **A key set is fetched at most once per window**, failure included; while no
  usable set is held the wait is at most 30 seconds (`emptyRetryWindow`). One fetch
  serves every caller waiting for it. A fetch outlives the caller that started it,
  or a browser closing its tab would lock the next sign-in out for a window.
- **An expired key set verifies nothing**, even when the provider is down: the
  provider removes a key by not listing it.
- **`Flow.Finish` consumes the sign-in with `Store.Regenerate`**, the store's one
  atomic step, before any request. Reading then deleting would let two callbacks
  through.
- **`Flow.Finish` takes the callback's address and compares its path** with
  `RedirectURL`'s, before the store is asked anything. A path per provider is what
  keeps two providers apart when neither sends `iss`.
- **`LoginValue.Identity` is the only user key this package gives.** A subject alone
  is ambiguous between two providers; no text here may suggest binding it.
- **A wrong state consumes nothing.** Otherwise a link to the callback cancels
  anybody's sign-in.
- **No provider text in an error.** `refusal.go` keeps a closed list of registered
  error codes; the rest is `other`. An `error_description` can hold the code. An
  error of the HTTP client with no SDK code goes through `callRefusal`, which drops
  its text: the standard library quotes a malformed `Location`.
- A new check cites its RFC section in a comment, and has a test that fails
  without it.

## What is not guaranteed

No revocation (ADR 0042), no refresh grant, no `at_hash`, no signed or encrypted
userinfo, no re-reading of the discovery document, and no replay protection for a
caller that uses `Provider` without `Flow`.

## Tests

`fake_provider_external_test.go` is the provider: each test sets what it answers and
counts requests per path. Providers shaped like GitLab and GitHub are in the
facade's tests, `pkg/v1/security/oidc`.
