# ADR 0262 — an empty slice stays non-nil where nil would say something else

- **Status**: Accepted on 2026-12-18 — 7 assisted finding(s) of KTN-VAR-NILSLICE
- **Date**: 2026-12-18
- **Deciders**: SDK maintainers
- **Area**: framework
- **Need**: decision
- **Related**: kitsunium/sdk#1680, kodflow/ktn-linter#1361

## Context

ktn-linter v1.54.0 reports 7 KTN-VAR-NILSLICE finding(s) on this tree as assisted: each rests on a heuristic, and only a verdict signed by a human and pinned to the declaration dismisses it. Each target was reviewed against the code; where a better form existed, the code was changed instead. These are the ones where the code stays.

## Decision

Each empty non-nil slice is part of a contract: JSON `[]` rather than `null`, a `(value, ok)` result where nil means "not this shape", a SQL bound that must not be NULL, or an encoded empty message as proto.Marshal returns it.

- `framework/internal/app/replace.go` `func:(*App).mockList`: mockList feeds the Studio's JSON, where an empty list must encode as [] and not null; its doc comment says so.
- `framework/internal/app/seal_json.go` `func:objectMembers`: objectMembers returns (members, ok): an empty non-nil slice says 'an object with no member', distinct from nil, false for 'not an object'.
- `framework/internal/app/seal_json.go` `func:arrayElems`: arrayElems returns (elems, ok): an empty non-nil slice says 'an empty array', distinct from nil, false for 'not an array'.
- `framework/internal/app/workflow.go` `func:(*WorkflowService).instanceList`: instanceList feeds the Studio's JSON, where an empty list must encode as [] and not null.
- `internal/service/data/codec/jsonpatch/jsonpatch.go` `func:Diff`: Diff's documented result is never nil, so an encoded patch with no edit is [] (a valid RFC 6902 document) and not null (an invalid one).
- `internal/service/data/docstore/sql_page.go` `func:bound`: bound must never be NULL in SQL; an empty non-nil []byte binds as the lowest key, which nil would bind as NULL.
- `third-party/codec/protobuf/codec.go` `func:(*protobufCodec).Marshal`: Marshal returns an empty non-nil slice for an empty message, as proto.Marshal does; a nil result would read as 'nothing encoded' to callers that compare against it.

The block below is what ktn-linter reads (`docs/adr`, its default verdict directory). Each entry is pinned to the declaration it judged: a change to that declaration brings its finding back. An entry dismisses nothing until `decided_by` and `decided_on` are filled in by the maintainer.

```yaml verdicts
verdicts:
  - rule: KTN-VAR-NILSLICE
    reason: heuristic
    path: framework/internal/app/replace.go
    decl: "func:(*App).mockList"
    occurrence: "node#30"
    pin: v1:4520f77d4d2e2b399f1d657fddb91fe8219aeffc462abafe978b029504471e51
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-VAR-NILSLICE
    reason: heuristic
    path: framework/internal/app/seal_json.go
    decl: "func:objectMembers"
    occurrence: "node#37"
    pin: v1:9523ec98b3dec0dfcf29446a823087ad7d519f7f449360b63f947f7b32d7bca3
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-VAR-NILSLICE
    reason: heuristic
    path: framework/internal/app/seal_json.go
    decl: "func:arrayElems"
    occurrence: "node#38"
    pin: v1:0bb5b4e3cc79f205a104b1260b9a4843f4a3a11b70ab9d0688e14b8b6b442a8c
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-VAR-NILSLICE
    reason: heuristic
    path: framework/internal/app/workflow.go
    decl: "func:(*WorkflowService).instanceList"
    occurrence: "node#31"
    pin: v1:9e5cd3deb772bdc1becd4bd8a2f27ba7399a1f2e2dbd86d0e16ed36eccf76d53
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-VAR-NILSLICE
    reason: heuristic
    path: internal/service/data/codec/jsonpatch/jsonpatch.go
    decl: "func:Diff"
    occurrence: "node#62"
    pin: v1:30cf48cfcfc88771251ac80540760db9fa58e0bbb064536f34c827870598f553
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-VAR-NILSLICE
    reason: heuristic
    path: internal/service/data/docstore/sql_page.go
    decl: "func:bound"
    occurrence: "node#19"
    pin: v1:efe4b55b27d5815c1782586641823e44dabb98e299dc2336dee26fa3326e13ac
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-VAR-NILSLICE
    reason: heuristic
    path: third-party/codec/protobuf/codec.go
    decl: "func:(*protobufCodec).Marshal"
    occurrence: "node#40"
    pin: v1:eb65e837017efd18a5ba0a3faa4d3e31ba11bd7344ff550fb5b40fb1cc863427
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
```

## Consequences

Once signed, the 7 finding(s) leave ktn-linter's report. A later edit of one of these declarations changes its pin, and the finding returns for a new review.

## Breaking changes

None. No code changes with this record.

## Alternatives considered

The one empty slice that served nothing, `pathchain.split`'s, was replaced by nil in kitsunium/sdk#1680: its caller reads the result by its length only.

## References

- kodflow/ktn-linter#1361 — the lint gate this record unblocks
