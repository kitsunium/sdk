# ADR 0258 — an interface named after the noun its method returns keeps its role suffix

- **Status**: Accepted on 2026-12-18 — 10 assisted finding(s) of KTN-INTERFACE-ERNAME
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

The block below is what ktn-linter reads (`docs/adr`, its default verdict directory). Each entry is pinned to the declaration it judged: a change to that declaration brings its finding back. An entry dismisses nothing until `decided_by` and `decided_on` are filled in by the maintainer.

```yaml verdicts
verdicts:
  - rule: KTN-INTERFACE-ERNAME
    reason: heuristic
    path: framework/internal/app/access.go
    decl: "type:AttrsProvider"
    occurrence: "type:AttrsProvider"
    pin: v1:608b8defe29e6d38201e83a1b1a9f3083a1908d701472cc5f0a0af81c76824ef
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-INTERFACE-ERNAME
    reason: heuristic
    path: framework/internal/app/classify_judge.go
    decl: "type:typeSource"
    occurrence: "type:typeSource"
    pin: v1:e9558ebabaea2f06429d7aea230a7932ddc28998adbc826b7b2bb34eed9581ed
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-INTERFACE-ERNAME
    reason: heuristic
    path: framework/internal/app/history_view.go
    decl: "type:formerSource"
    occurrence: "type:formerSource"
    pin: v1:78474e78e79e86dbfbf71547d24735b06599a7653d3557debf74776ebebe112c
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-INTERFACE-ERNAME
    reason: heuristic
    path: framework/internal/app/plug/mail_interface.go
    decl: "type:MailCaptureSource"
    occurrence: "type:MailCaptureSource"
    pin: v1:d247fc3875ab75cd7ff959fa22e7e90e96e6d126e53d662f4114af129acdde2f
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-INTERFACE-ERNAME
    reason: heuristic
    path: framework/internal/app/plug/store_interface.go
    decl: "type:MigratorProvider"
    occurrence: "type:MigratorProvider"
    pin: v1:1e0955f41da1182e6dbaef60c793e83215f4cd2d5f18bd28b0908eb9fc7b50fb
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-INTERFACE-ERNAME
    reason: heuristic
    path: framework/internal/app/plug/store_interface.go
    decl: "type:EntrySource"
    occurrence: "type:EntrySource"
    pin: v1:d9f3b704a55d4cf40c7010aa0143da238ce388b720a76f92fc2d248505078326
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-INTERFACE-ERNAME
    reason: heuristic
    path: framework/internal/app/plug/store_interface.go
    decl: "type:DocumentSource"
    occurrence: "type:DocumentSource"
    pin: v1:6a538865ba2d90fa7bd0dfda8bf2870a6f9152a3f6e41d9ba167001366c191f0
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-INTERFACE-ERNAME
    reason: heuristic
    path: framework/internal/app/trash_view.go
    decl: "type:trashSource"
    occurrence: "type:trashSource"
    pin: v1:644d9144e0a570b8a31f148a7c9ee57091caad4d5f6d68fe0aab8c580550cfce
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-INTERFACE-ERNAME
    reason: heuristic
    path: internal/service/data/codec/flatbuffers/types.go
    decl: "type:BytesProvider"
    occurrence: "type:BytesProvider"
    pin: v1:fa38fe1a5cd33dac511c0e07e441f358406b03cf9a886d915892693c9d438b8d
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-INTERFACE-ERNAME
    reason: heuristic
    path: internal/service/data/codec/multipart/codec.go
    decl: "type:BoundaryProvider"
    occurrence: "type:BoundaryProvider"
    pin: v1:1a7e79c68ee7ba34591801d6c796cc764b90cf7321070888d799950de9c1baa1
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
```

## Consequences

Once signed, the 10 finding(s) leave ktn-linter's report. A later edit of one of these declarations changes its pin, and the finding returns for a new review.

## Breaking changes

None. No code changes with this record.

## Alternatives considered

The -er form was tried on each and gives no word (`Attrser`, `Migratorer`, `Byteser`, `Boundarier`); where an agent noun exists (`MailComposer`) it promises a method the interface does not have. The two interfaces whose method is a verb were renamed in kitsunium/sdk#1680 (`plug.MailSender`, `flatbuffers.BytesSetter`).

## References

- kodflow/ktn-linter#1361 — the lint gate this record unblocks
