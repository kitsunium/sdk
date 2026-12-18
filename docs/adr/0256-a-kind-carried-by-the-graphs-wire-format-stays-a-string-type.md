# ADR 0256 — a kind carried by the graph's wire format stays a string type

- **Status**: Accepted on 2026-12-18 — 3 assisted finding(s) of KTN-CONST-STRENUM
- **Date**: 2026-12-18
- **Deciders**: SDK maintainers
- **Area**: framework
- **Need**: decision
- **Related**: kitsunium/sdk#1680, kodflow/ktn-linter#1361

## Context

ktn-linter v1.54.0 reports 3 KTN-CONST-STRENUM finding(s) on this tree as assisted: each rests on a heuristic, and only a verdict signed by a human and pinned to the declaration dismisses it. Each target was reviewed against the code; where a better form existed, the code was changed instead. These are the ones where the code stays.

## Decision

The three types are the vocabulary of the graph's JSON and of the Studio's TypeScript unions; their values are the strings on the wire.

- `framework/model/internal/core/edge_kind.go` `type:EdgeKind`
- `framework/model/internal/core/event_type.go` `type:EventType`
- `framework/model/internal/core/node_kind.go` `type:NodeKind`

EdgeKind, EventType and NodeKind stay string types: they are a wire format, the graph's JSON and the Studio's TypeScript unions carry these names, as each type's doc comment says. An int enum would change the encoded values.

The block below is what ktn-linter reads (`docs/adr`, its default verdict directory). Each entry is pinned to the declaration it judged: a change to that declaration brings its finding back. An entry dismisses nothing until `decided_by` and `decided_on` are filled in by the maintainer.

```yaml verdicts
verdicts:
  - rule: KTN-CONST-STRENUM
    reason: heuristic
    path: framework/model/internal/core/edge_kind.go
    decl: "type:EdgeKind"
    occurrence: "enum:EdgeKind"
    pin: v1:ce29856ef2cde993e36b65bd0c20771b5ca09d77f473ba5ee839bfa3ec2b91c1
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-CONST-STRENUM
    reason: heuristic
    path: framework/model/internal/core/event_type.go
    decl: "type:EventType"
    occurrence: "enum:EventType"
    pin: v1:a1c223555834bec67a46f81e14b12f7e460e3aac6883a56f02ef26136887883b
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-CONST-STRENUM
    reason: heuristic
    path: framework/model/internal/core/node_kind.go
    decl: "type:NodeKind"
    occurrence: "enum:NodeKind"
    pin: v1:e330ee2ae2f9f274065210e32394aaa5f0126e4bb97f4623e46b8a9ace9feeee
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
```

## Consequences

Once signed, the 3 finding(s) leave ktn-linter's report. A later edit of one of these declarations changes its pin, and the finding returns for a new review.

## Breaking changes

None. No code changes with this record.

## Alternatives considered

An int enumeration with a `String` method and JSON (un)marshallers would carry the same strings at the cost of a mapping that must be kept in step with the TypeScript side; nothing in the SDK compares or orders these kinds numerically.

## References

- kodflow/ktn-linter#1361 — the lint gate this record unblocks
