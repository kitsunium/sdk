# pkg/v1/security/oidc — OpenID Connect client

Public facade of `internal/service/security/oidc`
(ADR 0270).
`gen_facade.go` is generated from `design/security/oidc.yaml`; `doc.go` is the
contract a consumer reads.

| Symbol | Role |
|---|---|
| `Discover`, `NewProvider` | A provider, from its metadata or from endpoints written by hand |
| `Provider` | `AuthCodeURL`, `Exchange`, `VerifyIDToken`, `UserInfo`, `ClientCredentials`, `Endpoints` |
| `NewFlow`, `Flow` | `Start` and `Finish` over a `security/session` store |
| `NewState`, `NewNonce`, `NewCodeVerifier` | For a caller that keeps them itself |
| `Config`, `FlowConfig` | Settings; every zero is the safest value |

## What is not guaranteed

- **No revocation** (ADR 0042). An ID token says who signed in, once. It is not a
  session and must not be stored as one; `security/session` is.
- **`Exchange` and `VerifyIDToken` alone do not stop a replay.** `Flow` does, by
  consuming the sign-in before any request.
- No refresh grant, no `at_hash` check, no signed or encrypted userinfo.
- The discovery document is read once, by `Discover`.
- No cookie is written: the application seals `Start.Session.ID()` with a
  `session.Sealer` and sets `SameSite=Lax`. `Strict` would drop it on the
  provider's redirect.

## Constraints

- Being a provider is out of scope, as are the implicit and hybrid flows.
- A provider's quirk goes into the conformance test that bears its name:
  `TestConformanceGitLab…`, `TestConformanceGitHub…`. The fakes are in
  `provider_external_test.go`; nothing here reaches the network.
- The tests import only the standard library and `pkg/v1`.
