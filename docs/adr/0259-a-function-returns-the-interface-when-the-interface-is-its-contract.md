# ADR 0259 — a function returns the interface when the interface is its contract

- **Status**: Accepted on 2026-12-18 — 5 assisted finding(s) of KTN-INTERFACE-RETURN-CONCRETE
- **Date**: 2026-12-18
- **Deciders**: SDK maintainers
- **Area**: security
- **Need**: decision
- **Related**: kitsunium/sdk#1680, kodflow/ktn-linter#1361

## Context

ktn-linter v1.54.0 reports 5 KTN-INTERFACE-RETURN-CONCRETE finding(s) on this tree as assisted: each rests on a heuristic, and only a verdict signed by a human and pinned to the declaration dismisses it. Each target was reviewed against the code; where a better form existed, the code was changed instead. These are the ones where the code stays.

## Decision

Each function returns an interface because the interface is its contract: an exported option interface whose implementations are private, a clock port two clocks implement, or the result type of the switch the function is a case of, whose refusals must stay nil interfaces.

- `framework/internal/app/expose.go` `func:accessMarker`: accessMarker builds the exported option interface ExposeConfigurer that AnyUser and its siblings return; the interface is the API, its implementations are private on purpose.
- `internal/kernel/clock/manual.go` `func:(*ManualClock).newTimer`: newTimer is the body of ManualClock.NewTimer, whose return type Timer is the clock port's interface; a manual and a real clock must be interchangeable behind it.
- `internal/service/security/token/jwkbridge.go` `func:bindOctJWK`: bindOctJWK binds one key type, HS256, through bindSecret, whose result is the value type hs256Binding. It is one case of bindJWK's switch and returns that switch's result type, verifyingKey, so that its own refusal (`return nil, keyUnsuitable(...)`) reaches bindJWK as a nil interface. Returning hs256Binding would turn every refusal into a non-nil verifyingKey wrapping a zero binding, the hazard boundKeyValue.usable already guards against for the inner refusals.
- `internal/service/security/token/jwkbridge.go` `func:bindECJWK`: bindECJWK binds one key type, ES256, through bindP256Public (value type es256Verifying). Same reason as bindOctJWK: as a case of bindJWK's switch it returns verifyingKey, so its three own refusals stay nil interfaces; the concrete type would make each of them a non-nil verifyingKey over a nil *ecdsa.PublicKey.
- `internal/service/security/token/jwkbridge.go` `func:bindOKPJWK`: bindOKPJWK binds one key type, EdDSA, through bindEd25519Public (value type ed25519Verifying). Same reason as bindOctJWK: its own refusal stays a nil verifyingKey.

The block below is what ktn-linter reads (`docs/adr`, its default verdict directory). Each entry is pinned to the declaration it judged: a change to that declaration brings its finding back. An entry dismisses nothing until `decided_by` and `decided_on` are filled in by the maintainer.

```yaml verdicts
verdicts:
  - rule: KTN-INTERFACE-RETURN-CONCRETE
    reason: heuristic
    path: framework/internal/app/expose.go
    decl: "func:accessMarker"
    occurrence: "result:app.ExposeConfigurer"
    pin: v1:f8eb0eb670825c8d0d7cdce96899af2d8570f60724124f7207553f3a1ad90f8d
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-INTERFACE-RETURN-CONCRETE
    reason: heuristic
    path: internal/kernel/clock/manual.go
    decl: "func:(*ManualClock).newTimer"
    occurrence: "result:clock.Timer"
    pin: v1:fb1305f9f4a7830b8a25cb6b9d2498922abddda226a4d316e227c2df7dbf818e
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-INTERFACE-RETURN-CONCRETE
    reason: heuristic
    path: internal/service/security/token/jwkbridge.go
    decl: "func:bindOctJWK"
    occurrence: "result:token.verifyingKey"
    pin: v1:d2f9c7373cae6fcb62f675d988fe3c048f7e5c97536b6811da49cafe4d5fa0f3
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-INTERFACE-RETURN-CONCRETE
    reason: heuristic
    path: internal/service/security/token/jwkbridge.go
    decl: "func:bindECJWK"
    occurrence: "result:token.verifyingKey"
    pin: v1:d2f9c7373cae6fcb62f675d988fe3c048f7e5c97536b6811da49cafe4d5fa0f3
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-INTERFACE-RETURN-CONCRETE
    reason: heuristic
    path: internal/service/security/token/jwkbridge.go
    decl: "func:bindOKPJWK"
    occurrence: "result:token.verifyingKey"
    pin: v1:d2f9c7373cae6fcb62f675d988fe3c048f7e5c97536b6811da49cafe4d5fa0f3
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
```

## Consequences

Once signed, the 5 finding(s) leave ktn-linter's report. A later edit of one of these declarations changes its pin, and the finding returns for a new review.

## Breaking changes

None. No code changes with this record.

## Alternatives considered

Returning the concrete type would publish a private implementation (the option, the timer) or, for the three JWK bindings, turn each refusal into a non-nil interface over a zero binding.

## References

- kodflow/ktn-linter#1361 — the lint gate this record unblocks
