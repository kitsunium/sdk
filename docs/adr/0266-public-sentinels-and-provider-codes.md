# ADR 0266 — Public sentinels and provider codes

- **Status**: Proposed on 2026-12-20, implemented with [SDK #1686](https://github.com/kitsunium/sdk/issues/1686)
- **Date**: 2026-12-20
- **Deciders**: SDK maintainers
- **Area**: errs
- **Need**: decision
- **Amends**: [ADR 0019](0019-pkg-errs-public-construction.md), [ADR 0166](0166-a-facade-is-the-designs-and-a-forwarders-form-is-measured.md)
- **Related**: [ADR 0176](0176-an-error-sentinel-is-static-data-and-its-options-are-the-designs-fields.md)

## Context

An independent module cannot name the kernel error type. In the S02 revision
631 public variables inferred that type. Three writable function variables
also allowed a consumer to change error lookup throughout the process.

## Decision

Publish each sentinel as `error`. Keep the existing identity, code constant,
reason, status and messages. The design owns the type on every generated
re-export. Move the nine static declarations previously generated inside
public packages to the corresponding codec and logger core packages, including
the slog bridge. A public package can then re-export a value with an explicit
type using the pinned generator. No second implementation or fork of kit is
needed. The six hand-written bindings in BSON and proc follow the same rule.

Generate the public logger's `SinkConfig` from its existing full field list
with `decl: true`. The configuration and the four aliases it uses remain
together in the design. This removes a hand-written copy of the field list.
The public shape and the constructor body stay the same.

Keep `ReasonOf`, `PublicOf` and `PrivateOf` as fixed functions with the same
call signatures. Share the kernel's origin search, including custom As and
the first matching branch of a join. Read the field after the nil check at
each public entry point to keep the compiler's inline budget. Keep the
kernel's concrete return value inside the SDK.

Use `errs.Define(params, httpStatus)` for a provider sentinel. This public
function validates inputs at runtime. Invalid declarations return a typed
validation error with its own status. During configuration verify the
returned code and reason against the declaration. Use `New` and `Wrap` for
runtime errors and for reconstructing existing identities.

| Major | Allocation authority |
| --- | --- |
| 0–62 | SDK, including historical numbers already assigned |
| 63 | New Framework declarations |
| 64–127 | Applications and independent providers, coordinated by the product |

The SDK catalog rejects duplicate numeric declarations, even on disjoint
platforms. Re-exporting the same declaration is allowed. Compose provider
catalogs before deployment and reject duplicate numbers there too. The SDK
cannot discover unrelated third-party catalogs at runtime. No mutable global
registry is introduced. Matching uses code and reason for sentinels, and
`HasCode` includes the wrapping trail. Reusing a number with a different
reason would still make code-based routing ambiguous.

## Consequences

Use `CodeOf` in place of a direct method on a sentinel. Only `PublicOf` is
intended for client messages. `PrivateOf`, fields and arbitrary foreign causes
belong to operator diagnostics. Kernel formatting, including Go syntax, omits
private data. A foreign wrapper controls its own formatting.

The [migration check](../migration/errors/README.md) records the affected
symbols and exercises the contract in a separate Go module. This change
supplies the API for later moves. No SDK product is removed here.
