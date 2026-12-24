# internal/core/security/oidc — the relying party's values and refusals

Domain port-less core of `security/oidc` (ADR 0270).

| File | Holds |
|---|---|
| `client_auth.go` | `ClientAuth`: Auto, Basic, Post |
| `endpoints_value.go` | `EndpointsValue`: the four addresses, empty when absent |
| `tokens_value.go` | `TokensValue`: the tokens as `secret.Value`, scopes, expiry |
| `gen_codes.go` | The twenty codes of `0.2.39.*` |

## Constraints

- There is no port. A second provider is a configuration, not an implementation:
  an interface here would have one implementation and a mock.
- A token never has a `string` type. `secret.Value` redacts under every verb.
- Every refusal a caller may branch on has its own code. `StateMismatch` covers a
  forged, absent, replayed and expired-session callback on purpose: the answer to
  the browser is the same, and telling them apart helps only an attacker.
