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

The record first held three more, for `bindOctJWK`, `bindECJWK` and `bindOKPJWK` of `internal/service/security/token/jwkbridge.go`. A better form was found on 2026-12-24, when RS256 added a fourth: each returns its concrete type, and `asVerifyingKey` turns a refusal into a nil interface in one place. Their verdicts are removed with the findings.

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
```

## Consequences

Once signed, the 5 finding(s) leave ktn-linter's report. A later edit of one of these declarations changes its pin, and the finding returns for a new review.

## Breaking changes

None. No code changes with this record.

## Alternatives considered

Returning the concrete type would publish a private implementation (the option, the timer) or, for the three JWK bindings, turn each refusal into a non-nil interface over a zero binding.

## References

- kodflow/ktn-linter#1361 — the lint gate this record unblocks
