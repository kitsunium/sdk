# ADR 0277 — a version-floor refusal says since when

- **Status**: Accepted on 2026-12-25 — implemented in the same change (`framework/internal/core/entitlement`, `framework/internal/service/entitlement`, `framework/entitlement`); revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2026-12-25
- **Deciders**: kitsunium maintainers
- **Area**: framework
- **Need**: decision
- **Related**: [ADR 0079](0079-the-entitlement-split-x-sys-was-never-in-the-mechanism.md) (the engine this extends), [ADR 0271](0271-a-version-refusal-says-what-it-kept-from-being-granted.md) (what the refusal already carries), [ADR 0273](0273-a-license-status-can-be-read-without-the-network-and-authorises-nothing.md) (the status, which reports the floor)

## Context

A roster carries the lowest version allowed to run. When the vendor raises it, every build below stops at once. A product may want to leave its users some days. A machine that keeps files can record when it first saw the refusal; a job on a throwaway runner cannot, and would see its first day every time. The vendor knows the date, and the roster is signed.

## Decision

1. `Roster` gains `Floors []Floor` (`minvs`), the recent raises of the floor. `Floor` holds a `Version` (`v`) and the instant it became the floor, `At` (`at`, absent when unknown). `minv` alone still decides who is refused.
2. `UpdateRequiredError` gains `Since`: the earliest `At` among the recorded floors above the refused version. It is zero, which means unknown, when no recorded floor is above it or when one of those has no date. A raise published without a date gives every older build a zero `Since`: the caller has no date to count a delay from, and what it does then is its own decision.
3. The refusal stands. The engine grants no delay and knows no duration: the caller reads `Since` and decides. `Since` is as signed: the caller judges a date in the future.
4. A recorded floor that is not a SemVer version is ignored, as an unreadable `minv` is.
5. The publisher may drop old raises, if it keeps the newest one that is older than the longest delay any reader gives. An older build then gets that date, too late rather than too early, and past the delay all the same.

## Consequences / Semantics

- **A raise without a date leaves every older build without a delay counted from
  `Since`.** A product that counts from a record of its own on the machine is not bound
  by it, and a zero `Since` does not tell it such a raise from a roster that records none.
- **The publisher may make an undated raise by a separate and deliberate act**, never as
  what an ordinary raise falls back to, and may so take back a date already given: a
  build that had one from an earlier raise has none any more. It is the only rewriting of
  the history that is allowed. Dropping old raises (point 5) changes no date that counts.
- Later raises do not move the date of a build that was already below the floor.

Rosters published before the field, and `UpdateRefusal`, which reads no roster, give a zero `Since`. Clients built before it ignore the field. A date is only as good as the publisher's clock.

## Breaking changes

None: one type and two fields are added. Unkeyed literals of the two structs have to be completed.

## Alternatives considered

- One date beside `minv`. It moves with each raise: with frequent releases, a build that is never updated would never reach the end of its delay.
- A second, older floor below which nothing is tolerated. The date a user is told would be lost, and the vendor would have to fix the duration for every product.
- The release date from a release API. It is not signed.

## Deferred

None.

## References

- `framework/internal/core/entitlement/roster.go` (`RosterValue.Floors`, `FloorValue`)
- `framework/internal/service/entitlement/version.go` (`UpdateRequiredError.Since`, `floorSince`)
