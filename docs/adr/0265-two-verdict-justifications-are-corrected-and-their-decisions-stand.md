# ADR 0265 — two verdict justifications are corrected and their decisions stand

- **Status**: Proposed on 2026-12-20 — implemented in the same change (`docs/adr/0257-a-value-handed-unchanged-to-encoding-json-stays-any.md`, `docs/adr/0263-a-command-table-is-keyed-by-the-word-the-user-types.md`, `docs/adr/INDEX.md`), for the owner to accept or refuse before it merges; revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2026-12-20
- **Deciders**: SDK maintainers
- **Area**: framework
- **Need**: record
- **Amends**: [ADR 0257](0257-a-value-handed-unchanged-to-encoding-json-stays-any.md) (what two of its functions call), [ADR 0263](0263-a-command-table-is-keyed-by-the-word-the-user-types.md) (what `EnableStores` keys, and why the tables are not open)

## Context

ADR 0257 and ADR 0263 each hold a signed verdict per declaration, pinned to that declaration. Reading the code again, four passages of their justifications describe something the code does not do. The decisions do not depend on them, but a justification that is wrong is read as the reason, and a merged ADR is not edited: its signed blocks are the record of what was judged.

## Decision

The decisions of ADR 0257 and ADR 0263 stand unchanged. Where their text disagrees with this record on the points below, this record is the reading.

**ADR 0257, `decodeJSONBody`** (`framework/internal/service/selfupdate/transport.go`). The text says the function hands `into` unchanged to encoding/json's `Decode`. It does not call `Decode`: it reads a bounded body (`io.ReadAll` over an `io.LimitReader` one byte past the cap), refuses a body beyond the cap, and then calls `json.Unmarshal(raw, into)`. `into` still reaches a function whose own parameter is `any`, unchanged and never inspected, so `any` stays the honest type.

**ADR 0257, `writeJSON`** (`framework/internal/app/endpoint.go`). The text says it hands `v` to encoding/json's `Encode`. It calls `json.Marshal(v)` and writes the bytes itself. The same reasoning holds: `v` is passed unchanged to a parameter of type `any`.

**ADR 0263, `EnableStores`** (`framework/internal/app/store_enable.go`). The text says it maps store names, as the product's configuration writes them, to their enablers, and its Decision opens with "or the store name as the product's configuration writes it". The map is the `commands` field of the store hooks: Main's commands on the stores, `migrate`, `privacy`, `revisions`, `data` and `watch`, which `storeCommand` looks up by the word the dispatcher received. Its key is the word typed on the command line, like those of `mainCommands` and `privacyCommands`; no store name and no configuration is involved.

**ADR 0263, the open set.** The Alternatives section says the set is open, a product adding its own commands and stores. None of the three tables is built from a product's declarations: the framework fixes each of them, and a product's own CLI commands are resolved before `mainCommands` is consulted, by `cliCommand`, outside these tables. The reason that stands is the other one: a typed key would have to be parsed from the word on the command line before every lookup.

## Consequences / Semantics

- The three verdicts concerned, `decodeJSONBody`, `EnableStores` and (for its wording) `writeJSON`, keep their signature, their pin and their date: no declaration changes, so no pin changes.
- ADR 0257 and ADR 0263 gain an `Amended by` header line pointing here; nothing else in either file differs, and their `verdicts` blocks, `decided_by`, `decided_on` and pins are byte for byte what was signed.
- No verdict block is added: this record dismisses nothing.

## Breaking changes

None. No code changes with this record.

## Alternatives considered

Editing the four passages in place would be shorter, but ADR 0257 and ADR 0263 are merged and their blocks are signed; rewriting their text under a signature that predates the rewrite is what the rule of immutable ADRs exists to prevent. Superseding them would withdraw two decisions that are right.

## Deferred

None.

## References

- [ADR 0257](0257-a-value-handed-unchanged-to-encoding-json-stays-any.md), [ADR 0263](0263-a-command-table-is-keyed-by-the-word-the-user-types.md)
- `framework/internal/service/selfupdate/transport.go` (`decodeJSONBody`), `framework/internal/app/endpoint.go` (`writeJSON`), `framework/internal/app/store_enable.go` (`EnableStores`, `storeCommand`), `framework/internal/app/main.go` (`mainCommands`), `framework/internal/app/cli.go` (`cliCommand`)
