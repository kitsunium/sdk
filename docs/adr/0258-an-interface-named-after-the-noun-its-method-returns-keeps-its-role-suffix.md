# ADR 0258 — an interface named after the noun its method returns keeps its role suffix

- **Status**: Accepted on 2026-12-18 — the names stand; no verdict is left to hold since ktn-linter 1.56.0
- **Date**: 2026-12-18
- **Deciders**: SDK maintainers
- **Area**: framework
- **Need**: decision
- **Related**: kitsunium/sdk#1680, kodflow/ktn-linter#1361

## Context

ktn-linter v1.54.0 reports 10 KTN-INTERFACE-ERNAME finding(s) on this tree as assisted: each rests on a heuristic, and only a verdict signed by a human and pinned to the declaration dismisses it. Each target was reviewed against the code; where a better form existed, the code was changed instead. These are the ones where the code stays.

## Decision

Each method is a noun, a noun phrase or a participle (`Attrs`, `Migrator`, `KeyedEntries`, `Documents`, `Composed`, `Bytes`, `Boundary`, three private accessors): there is no verb to form an agent noun from, and Provider or Source names the role the implementation plays.

- `framework/internal/app/access.go` `type:AttrsProvider`: Attrs is a plural noun, not a verb: there is no agent noun to form, and the stdlib's -er-from-a-noun names (Stringer, LogValuer) exist only for a single value, never a list. Provider says the role exactly: the caller's principal type provides the attributes authz evaluates.
- `framework/internal/app/classify_judge.go` `type:typeSource`: dataTypes is a noun phrase that returns the types a declaration carries; an -er of it (typeDataer) is no word. Source names the role: the building blocks are where the Studio's data types come from.
- `framework/internal/app/history_view.go` `type:formerSource`: formerShown is a participle phrase, an accessor of what was shown, not an action; no agent noun exists. Source names what the store is to the Studio: where former values come from.
- `framework/internal/app/plug/mail_interface.go` `type:MailCaptureSource`: Composed is a past participle: it reads the last message the transport has already composed. The agent noun MailComposer would promise a method that composes on request, which this interface does not have; Source says it hands back what it captured.
- `framework/internal/app/plug/store_interface.go` `type:MigratorProvider`: Migrator is a factory method named after its product, as OpenTelemetry's TracerProvider.Tracer and MeterProvider.Meter are. The -er form (Migratorer) is no word, and the Provider suffix is exactly the idiom: a Database that provides Migrators.
- `framework/internal/app/plug/store_interface.go` `type:EntrySource`: KeyedEntries is a noun phrase that lists records as they rest; there is no verb to form an agent noun from. Source says what the engine is to a sealing store: where its entries come from.
- `framework/internal/app/plug/store_interface.go` `type:DocumentSource`: Documents is a noun accessor (the document store the engine runs on, and whether there is one). Source names the role a data copy reads through; an -er of a plural noun is no word.
- `framework/internal/app/trash_view.go` `type:trashSource`: trashShown is a participle phrase, an accessor of the listed trash, not an action. Source names what the store is to the Studio: where trashed records come from.
- `internal/service/data/codec/flatbuffers/types.go` `type:BytesProvider`: Bytes is a noun accessor; the stdlib has a Stringer for String but no -er for Bytes, and Byteser is no word. Provider is the role: the argument provides an already-encoded payload, the read side of its sibling BytesSetter.
- `internal/service/data/codec/multipart/codec.go` `type:BoundaryProvider`: Boundary is a noun accessor, as mime/multipart.Writer.Boundary is in the stdlib; Boundarier is no word. Provider says what the encoder is to a streaming caller: it provides the delimiter before the first byte.

The record first held one signed verdict for each of these ten names. ktn-linter 1.56.0 accepts a role name such as `Provider` or `Source` over a method that names a thing, so it no longer reports any of them, and a verdict whose finding is gone fails the run. The ten verdicts are removed with the findings; the decision above is unchanged.

## Consequences

The ten names need no verdict from ktn-linter 1.56.0 on. An earlier release reports them again: the lint gate is to run 1.56.0 or later.

## Breaking changes

None. No code changes with this record.

## Alternatives considered

The -er form was tried on each and gives no word (`Attrser`, `Migratorer`, `Byteser`, `Boundarier`); where an agent noun exists (`MailComposer`) it promises a method the interface does not have. The two interfaces whose method is a verb were renamed in kitsunium/sdk#1680 (`plug.MailSender`, `flatbuffers.BytesSetter`).

## References

- kodflow/ktn-linter#1361 — the lint gate this record unblocks
