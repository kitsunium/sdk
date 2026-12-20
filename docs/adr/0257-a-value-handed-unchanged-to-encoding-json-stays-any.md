# ADR 0257 — a value handed unchanged to encoding/json stays `any`

- **Status**: Accepted on 2026-12-18 — 5 assisted finding(s) of KTN-INTERFACE-ANYUSE
- **Date**: 2026-12-18
- **Deciders**: SDK maintainers
- **Area**: framework
- **Need**: decision
- **Amended by**: [ADR 0265](0265-two-verdict-justifications-are-corrected-and-their-decisions-stand.md) — what `decodeJSONBody` and `writeJSON` call; the decision stands
- **Related**: kitsunium/sdk#1680, kodflow/ktn-linter#1361

## Context

ktn-linter v1.54.0 reports 5 KTN-INTERFACE-ANYUSE finding(s) on this tree as assisted: each rests on a heuristic, and only a verdict signed by a human and pinned to the declaration dismisses it. Each target was reviewed against the code; where a better form existed, the code was changed instead. These are the ones where the code stays.

## Decision

Each function hands its parameter unchanged to encoding/json, whose own parameter is `any`; the function inspects nothing, so `any` is the honest type.

- `framework/internal/app/endpoint.go` `func:writeJSON`: writeJSON hands v unchanged to encoding/json's Encode, whose own parameter is any; any is the honest type of a value it never inspects.
- `framework/internal/app/privacycmd_print.go` `func:writeIndented`: writeIndented hands v unchanged to encoding/json, whose own parameter is any.
- `framework/internal/service/selfupdate/transport.go` `func:decodeJSONBody`: decodeJSONBody hands into unchanged to encoding/json's Decode, whose own parameter is any.
- `tools/genindex/apicheck.go` `func:encodedRecord`: encodedRecord hands rec unchanged to encoding/json, whose own parameter is any.
- `tools/netgate/main.go` `func:printJSON`: printJSON hands v unchanged to encoding/json, whose own parameter is any.

The block below is what ktn-linter reads (`docs/adr`, its default verdict directory). Each entry is pinned to the declaration it judged: a change to that declaration brings its finding back. An entry dismisses nothing until `decided_by` and `decided_on` are filled in by the maintainer.

```yaml verdicts
verdicts:
  - rule: KTN-INTERFACE-ANYUSE
    reason: heuristic
    path: framework/internal/app/endpoint.go
    decl: "func:writeJSON"
    occurrence: "param:v"
    pin: v1:d0291ff03f19a05146de85d1bfdc769bf2d4723328d1157c694315b0c3c92d91
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-INTERFACE-ANYUSE
    reason: heuristic
    path: framework/internal/app/privacycmd_print.go
    decl: "func:writeIndented"
    occurrence: "param:v"
    pin: v1:859d60220df5a2ea33232d7d2bd8b6395c9dbdb769e5272e97cd2c691bf56ca4
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-INTERFACE-ANYUSE
    reason: heuristic
    path: framework/internal/service/selfupdate/transport.go
    decl: "func:decodeJSONBody"
    occurrence: "param:into"
    pin: v1:07bf96d8071e1dd29e9991a50d13b06fd1107460a45f77b5ddafec9893aa2fa1
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-INTERFACE-ANYUSE
    reason: heuristic
    path: tools/genindex/apicheck.go
    decl: "func:encodedRecord"
    occurrence: "param:rec"
    pin: v1:0abef1c131ad94c2462a050068d4c22551e69b8b687c4557de04b93501ab2452
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-INTERFACE-ANYUSE
    reason: heuristic
    path: tools/netgate/main.go
    decl: "func:printJSON"
    occurrence: "param:v"
    pin: v1:9dc1272991a5ce61340a4a1a01d9885696a63c42b1c0aac236ea22d9f3eac7f0
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
```

## Consequences

Once signed, the 5 finding(s) leave ktn-linter's report. A later edit of one of these declarations changes its pin, and the finding returns for a new review.

## Breaking changes

None. No code changes with this record.

## Alternatives considered

A type parameter would compile to the same call and add an instantiation per caller type; a narrower interface does not exist, since encoding/json accepts any value.

## References

- kodflow/ktn-linter#1361 — the lint gate this record unblocks
