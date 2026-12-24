# ADR 0271 — a version refusal says what it kept from being granted

- **Status**: Proposed on 2026-12-24 — implemented in the same change (`framework/internal/service/entitlement`, `framework/entitlement`), for the owner to accept or refuse before it merges; revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2026-12-24
- **Deciders**: kitsunium maintainers
- **Area**: framework
- **Need**: decision
- **Related**: [ADR 0079](0079-the-entitlement-split-x-sys-was-never-in-the-mechanism.md) (the engine this extends), [ADR 0264](0264-a-ci-seat-names-its-forge-and-trusts-only-a-signed-issuer.md) (the CI seat a refusal may carry)

## Context

A signed roster can mandate a minimum version. `Verify` checked it before
looking up the machine, and a build below it received an `UpdateRequiredError`
with two versions and nothing else.

A product that wants to keep part of its features available while the machine
updates needs to know whether that machine is entitled. The refusal did not say,
and a revoked machine, an expired one and a paying one looked the same. The only
way to find out was to verify the roster a second time with a version that
passes, which is a second decision and one step away from skipping the floor.

## Decision

1. **`UpdateRequiredError` gains `Grant *Grant` and `GrantErr error`.**
   `Grant` is what `Verify` would have returned had the version cleared the
   floor: same subject, deadline, CI account and `Offline`. It is set only when
   the whole authorisation succeeded: the machine is listed, its term is open,
   its key is the published one and it proved it holds it. Otherwise `GrantErr`
   says why. One of the two is set on every refusal `Verify` returns.

2. **The refusal stands.** `Verify` still returns a zero `Grant` and an error.
   The field is information about an entitlement, not an authorisation; what a
   product allows below the floor is the product's decision.

3. **`errors.Is` answers one thing.** `Unwrap` returns `ErrUpdateRequired`
   alone. A revoked machine below the floor does not match `ErrRevoked`: a
   caller that dispatches on sentinels keeps the answer it had, and one that
   wants the other reads `GrantErr`.

4. **`UpdateRefusal(current, floor)` leaves both nil.** It is built from two
   strings, with no roster read.

## Consequences / Semantics

- **The authorisation now runs below the floor.** The refusal used to be
  immediate once the roster was read. It now costs what a successful
  verification costs: the identity is asked for its fingerprint and for a
  possession proof, which on some key stores prompts somebody, and in CI the
  run's token and the issuer's public keys are requested.
- **A failure of that computation changes nothing else.** Whatever goes wrong
  in it is reported in `GrantErr`. The refusal, its text and its log lines are
  the ones a build below the floor already got.
- Which refusal wins is unchanged: the clock, then the roster, then the version,
  then the machine. A roster that cannot be read still refuses before the
  version is looked at.
- A carried grant has a deadline like any other, and `Grant.Expired` applies.

## Breaking changes

None for keyed literals and for readers. A composite literal of
`UpdateRequiredError` written without field names stops compiling, which v0
allows (ADR 0040).

## Alternatives considered

- **Returning the grant beside the error.** `Verify` has always returned a zero
  grant with an error, and a caller that ignores the error would then hold a
  usable one.
- **Joining both errors in `Unwrap`.** A dispatch written before this change
  could then answer "revoked" where it answered "update", depending on the order
  of its cases.
- **A second method, asked after the refusal.** It would fetch and judge the
  roster again, and the two answers could come from two rosters.
- **An option to skip the computation.** No caller has asked for one, and the
  cost is that of a verification that succeeds.

## Deferred

None.

## References

- `framework/internal/service/entitlement/version.go` (`UpdateRequiredError`)
- `framework/internal/service/entitlement/service.go` (`Verify`, `authorise`)
