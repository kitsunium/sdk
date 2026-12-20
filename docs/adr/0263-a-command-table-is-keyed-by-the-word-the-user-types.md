# ADR 0263 — a command table is keyed by the word the user types

- **Status**: Accepted on 2026-12-18 — 3 assisted finding(s) of KTN-VAR-STRMAP
- **Date**: 2026-12-18
- **Deciders**: SDK maintainers
- **Area**: framework
- **Need**: decision
- **Amended by**: [ADR 0265](0265-two-verdict-justifications-are-corrected-and-their-decisions-stand.md) — what `EnableStores` keys and why the tables are not open; the decision stands
- **Related**: kitsunium/sdk#1680, kodflow/ktn-linter#1361

## Context

ktn-linter v1.54.0 reports 3 KTN-VAR-STRMAP finding(s) on this tree as assisted: each rests on a heuristic, and only a verdict signed by a human and pinned to the declaration dismisses it. Each target was reviewed against the code; where a better form existed, the code was changed instead. These are the ones where the code stays.

## Decision

Each map is keyed by the input itself: the word typed on the command line, or the store name as the product's configuration writes it.

- `framework/internal/app/main.go` `func:(*App).mainCommands`: mainCommands is the command table, keyed by the word the user types on the command line; the string key is the input itself, not an enumeration.
- `framework/internal/app/privacycmd.go` `func:(*App).privacyCommands`: privacyCommands is the privacy command table, keyed by the word the user types; the string key is the input.
- `framework/internal/app/store_enable.go` `func:EnableStores`: EnableStores maps store names as written in the product's configuration to their enablers; the string key is the configuration's own vocabulary.

The block below is what ktn-linter reads (`docs/adr`, its default verdict directory). Each entry is pinned to the declaration it judged: a change to that declaration brings its finding back. An entry dismisses nothing until `decided_by` and `decided_on` are filled in by the maintainer.

```yaml verdicts
verdicts:
  - rule: KTN-VAR-STRMAP
    reason: heuristic
    path: framework/internal/app/main.go
    decl: "func:(*App).mainCommands"
    occurrence: "lit:14"
    pin: v1:4cdc95a41e0516f546e5fee72565b506d63e12ba1a1f53b4d9f9461143008330
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-VAR-STRMAP
    reason: heuristic
    path: framework/internal/app/privacycmd.go
    decl: "func:(*App).privacyCommands"
    occurrence: "lit:8"
    pin: v1:87a4f42339ddc77e2b5ffa4a9f31731104f32d204158bca147fe98cff521979d
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-VAR-STRMAP
    reason: heuristic
    path: framework/internal/app/store_enable.go
    decl: "func:EnableStores"
    occurrence: "lit:5"
    pin: v1:9616ec8aead41f7c84df7e1d3fcf132c9c8411099c58db0c7837e731c34db103
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
```

## Consequences

Once signed, the 3 finding(s) leave ktn-linter's report. A later edit of one of these declarations changes its pin, and the finding returns for a new review.

## Breaking changes

None. No code changes with this record.

## Alternatives considered

A typed key would have to be parsed from that same string before every lookup, and the set is open: a product adds its own commands and stores.

## References

- kodflow/ktn-linter#1361 — the lint gate this record unblocks
