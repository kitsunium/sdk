# ADR 0285 — an access point may give a license an identifier for the documents made under it

- **Status**: Accepted — implemented in the same change (`framework/internal/core/entitlement`, `framework/internal/service/entitlement`); revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2026-12-28
- **Deciders**: kitsunium maintainers
- **Area**: framework
- **Need**: decision
- **Related**: [ADR 0276](0276-an-access-point-may-answer-before-the-roster.md) (the signed answer this reads one more member of)

## Context

A product writes documents, and its vendor may want to tell which license one was
made under. The subject would say it, to every reader of the document as well: a
roster is public and lists the subjects. A digest of the subject says as much, since
whoever has the roster can compute it.

An access point answers one machine, under a signature. It can give an identifier
that only the vendor can trace back.

## Decision

1. **The signed document of an access point may carry `reportId`**, an opaque text the
   vendor's service draws at random for one license. It is covered by the signature
   like the rest. An answer without it is as good.
2. **`Grant.ReportID` returns it**, for an answer given now or kept, and in the grant
   an `UpdateRequiredError` carries. It is empty when the roster decided, with no
   access point and in a CI run: a roster is public and never carries it.
3. **One that cannot be read counts as none and never refuses the answer**: a value
   that is not a text, or a text that is not 1 to 128 ASCII letters, digits, `.`,
   `_` and `-` beginning with a letter or a digit. A product writes it into
   documents and may name a file or a link after it.
4. **It authorises nothing** and changes no deadline. No error, log or `String()` of
   the SDK carries it.

## Consequences / Semantics

- How it is drawn is the access point's part. One derived from the subject would undo
  the point of it.
- Documents made while the roster decides carry no identifier.
- An access point that changes it is followed at the next answer: a kept answer still
  gives the earlier one, for a day at most.

## Breaking changes

None for keyed literals and readers. A composite literal of `Grant` written without
field names stops compiling, which v0 allows (ADR 0040).

## Alternatives considered

- **The subject, or a digest of it.** Both can be matched against the public roster.
- **A member of the roster.** It would publish the link it is there to hide.
- **Returning every member the engine does not know.** It would make a contract of
  whatever an access point sends.

## Deferred

None.

## References

- `framework/internal/core/entitlement/grant.go` (`GrantValue`)
- `framework/internal/service/entitlement/endpoint_answer.go` (`endpointAnswer`), `endpoint.go` (`judgeAnswer`)
