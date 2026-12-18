# ADR 0260 — independent settings stay named booleans

- **Status**: Accepted on 2026-12-18 — 5 assisted finding(s) of KTN-STRUCT-FLAGS
- **Date**: 2026-12-18
- **Deciders**: SDK maintainers
- **Area**: framework
- **Need**: decision
- **Related**: kitsunium/sdk#1680, kodflow/ktn-linter#1361

## Context

ktn-linter v1.54.0 reports 5 KTN-STRUCT-FLAGS finding(s) on this tree as assisted: each rests on a heuristic, and only a verdict signed by a human and pinned to the declaration dismisses it. Each target was reviewed against the code; where a better form existed, the code was changed instead. These are the ones where the code stays.

## Decision

Each struct holds independent settings, each set by its own option or struct-literal field and read by name; no caller combines them as a set.

- `framework/internal/app/command.go` `type:commandOptions`: commandOptions holds independent settings each set by its own functional option and read by name (queued, noTransaction, deliveriesGiven); they are not a set of flags combined by callers, and a bitfield would replace named reads by masks.
- `framework/internal/app/secret.go` `type:secretOptions`: secretOptions holds independent settings, each set by its own functional option and read by name; a bitfield would replace named reads by masks with no caller combining them.
- `framework/internal/app/store.go` `type:storeOptions`: storeOptions holds independent settings, each set by its own functional option and read by name.
- `internal/service/app/consensus/raft/raft.go` `type:Config`: raft.Config's booleans (Lease, CanVote, NoTable) are independent switches of the step function, each documented on its own field and set by name in a struct literal; a flags word would replace self-describing literals by OR-ed constants.
- `internal/service/data/codec/jsonshape/tag.go` `type:tagOptions`: tagOptions holds the parsed options of a struct tag (omitempty, string, ...), each a distinct option read by name, the shape encoding/json keeps internally.

The block below is what ktn-linter reads (`docs/adr`, its default verdict directory). Each entry is pinned to the declaration it judged: a change to that declaration brings its finding back. An entry dismisses nothing until `decided_by` and `decided_on` are filled in by the maintainer.

```yaml verdicts
verdicts:
  - rule: KTN-STRUCT-FLAGS
    reason: heuristic
    path: framework/internal/app/command.go
    decl: "type:commandOptions"
    occurrence: "type:commandOptions"
    pin: v1:d2775d0ea105592baf386ea7e7fd1f5a37a06b1fa5ab8bb0fcdf75b86cfb9ec7
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-STRUCT-FLAGS
    reason: heuristic
    path: framework/internal/app/secret.go
    decl: "type:secretOptions"
    occurrence: "type:secretOptions"
    pin: v1:eb390c3694a20d0e3ac171e13ccd8155c4a57cd06bf3410ff98543a96d9fff40
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-STRUCT-FLAGS
    reason: heuristic
    path: framework/internal/app/store.go
    decl: "type:storeOptions"
    occurrence: "type:storeOptions"
    pin: v1:39cb489c1134340f736567a018b4f8692be1a099a16383a3df73adf92fc7cf89
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-STRUCT-FLAGS
    reason: heuristic
    path: internal/service/app/consensus/raft/raft.go
    decl: "type:Config"
    occurrence: "type:Config"
    pin: v1:d725a3dd9f411e239051521fed0342b5a3c56d4ae3dbcabf46a7b21d6e0afdd6
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-STRUCT-FLAGS
    reason: heuristic
    path: internal/service/data/codec/jsonshape/tag.go
    decl: "type:tagOptions"
    occurrence: "type:tagOptions"
    pin: v1:3e7d6038e49bc60021afabcc216e117b61b6b29ea35b7c5d480dec72e4f31933
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
```

## Consequences

Once signed, the 5 finding(s) leave ktn-linter's report. A later edit of one of these declarations changes its pin, and the finding returns for a new review.

## Breaking changes

None. No code changes with this record.

## Alternatives considered

A flags word would replace self-describing reads and literals by masks and OR-ed constants, for structs that are built once per command, store, secret, tag or raft node.

## References

- kodflow/ktn-linter#1361 — the lint gate this record unblocks
