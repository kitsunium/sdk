# ADR 0280 — a term may be followed by a signed grace, and a grant says where it stands

- **Status**: Proposed on 2026-12-27 — implemented in the same change (`framework/internal/core/entitlement`, `framework/internal/service/entitlement`, `framework/entitlement`), for the owner to accept or refuse before it merges; revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2026-12-27
- **Deciders**: kitsunium maintainers
- **Area**: framework
- **Need**: decision
- **Related**: [ADR 0079](0079-the-entitlement-split-x-sys-was-never-in-the-mechanism.md) (the engine this extends), [ADR 0264](0264-a-ci-seat-names-its-forge-and-trusts-only-a-signed-issuer.md) (the CI seat), [ADR 0273](0273-a-license-status-can-be-read-without-the-network-and-authorises-nothing.md) (the status), [ADR 0276](0276-an-access-point-may-answer-before-the-roster.md) (the signed answer), [ADR 0277](0277-a-version-floor-refusal-says-since-when.md) (the version floor)

## Context

A license stops at the end of its term, and the verification before it said nothing.
`Verify` returns a grant whose deadline is at most a day away and does not name the
term, so a product cannot warn its user. Then `ErrLicenseExpired` comes at once, with no
time to renew.

A product could add days of its own after `ErrLicenseExpired`. It would be serving on a
refusal, from a delay the vendor did not sign and that anybody can change on the machine.

## Decision

1. **The vendor signs the end of a grace, by subject.** `Subject` gains `GraceEndsAt`
   (`grace`), and so does the answer of an access point (`graceEndsAt`). It is a date and
   not a duration: it is read as `exp` is, it is compared to a clock and to nothing else,
   and the reader needs no unit, no rounding and no ceiling. The SDK knows no length: how
   long a grace lasts is what the vendor signs.

2. **A license serves until the later of the two dates.** The last instant is served, as
   the last instant of a term is. `ErrLicenseExpired` is returned after it. These are read
   as no grace: the field absent, zero, a date that is not after the term, and any date
   beside a subject without a term. A grace only moves an end later; it never brings one
   forward, and it creates none. An access point leaves the last instant to the roster: its
   `active` answer decides only before the end, and at that very instant the roster grants
   or refuses, or cannot be read.

3. **`Grant` says where the term stands.** `State` is `TermActive`, `TermExpiringSoon` or
   `TermInGrace`, with `ExpiresAt`, the end of the term, and `GraceEndsAt`, the end of the
   grace when one is signed, before it begins too. It is the state at `VerifiedAt`.

4. **The product chooses the notice**, with `Service.WithExpiryNotice`. It is how long
   before the end of the term the state becomes `TermExpiringSoon`. Zero, the default,
   announces nothing. The grace is reported either way.

5. **The state decides nothing.** `NotAfter` is the earliest of 24 hours, the roster's or
   the answer's window, and the end of the term with its grace. `RosterLifetime` does not
   change: a machine in its grace needs a fresh roster every day, as any other.

6. **A revocation has no grace.** A subject that is not in the roster, and a signed
   `revoked`, refuse with `ErrRevoked` whatever dates stand beside them.

7. **An access point says `active` for as long as the license serves, its grace
   included**, with the two dates, and `expired` only after. The verifier reads
   `graceEndsAt` beside `active` alone. A signed `expired` refuses, even with a grace that
   is not over: only a signature says no (ADR 0276 §7), and what it said no to is not
   turned into a yes by a date, nor lost to one that cannot be read. Beside `active`, a
   `graceEndsAt` that is not a date makes the answer "cannot tell". A kept `active` answer
   is judged again at each use, so it enters the grace by itself, and still serves for 24
   hours at most.

8. **CI follows the devices.** `CIEntitlement` gains the same `GraceEndsAt`, and a seat is
   refused with `ErrCINotEntitled` after it. When a GitHub account is listed under both
   spellings, the entry that ends first wins, its grace counted.

9. **`CachedStatus` follows `Verify`.** `Status` gains `GraceEndsAt` and `State`, by the
   same rules and the same notice. It returns `ErrLicenseExpired` after the grace.

10. **The version floor is judged as before.** A build below it is refused, in its grace
    or not, and `UpdateRequiredError.Grant` carries the state like any other grant.

11. **The dates are read strictly.** A grace that is not a date refuses the whole roster,
    as a wrong `exp` does. Unlike the history of ADR 0277, this member decides who is
    served.

## Consequences / Semantics

- **A roster without the field is decided as it was.** `omitzero` leaves the member out
  when there is no grace, so such a roster is also written as it was.
- **A build that predates the field ignores it** and refuses at the end of the term. That
  is stricter than what was signed, never looser. With an access point, such a build reads
  an `active` answer whose term is over as "cannot tell", and the roster then refuses it.
- **The publisher keeps a license in its grace in the roster.** Taking the subject out at
  the end of the term revokes it.
- **A grant can cross the end of a term.** Given an hour before it, with a grace signed,
  it serves past it, and its `State` still says what it said. A process that runs for long
  verifies again, or reads the two dates.
- An access point that does not know the grace says `expired` at the end of the term, and
  refuses. The grace has to be signed in both places to serve in both.
- The end of a grace is read on the local clock, like every date here. A frozen clock is
  not answered, and a longer grace does not make it worse than a longer term would.
- **A roster is public, so the end of each grace is public too**, as the end of each term
  is.

## Breaking changes

None for keyed literals and for readers: fields, one type, three constants and
one method are added. A literal of `Subject`, `CIEntitlement`, `Grant` or `Status` written
without field names stops compiling, which v0 allows (ADR 0040). `Grant` and `Status` stay
comparable, and their two dates are in UTC, so two readings of one document give the same
dates. A comparison with a literal now has to name the term.

## Alternatives considered

- **A number of days.** It needs a unit and a rounding, a subject without a term has to be
  handled apart, and a wrong number is not seen as easily as a wrong date.
- **One length for the whole roster.** The vendor could not grant or end the grace of one
  customer.
- **Moving `exp` later.** Installed builds would follow, but nobody could tell the user
  that the term is over.
- **An error that carries a grant.** It is what a refusal for the version does (ADR 0271).
  Here the license does serve: an error would have every caller stop on it.
- **A fourth status, `grace`, from the access point.** Installed builds would not know it,
  and the two dates already say it.
- **Reading a grace beside `expired`.** One more way to turn a refusal into a yes, for
  something `active` already says.
- **A ceiling on the length.** The SDK would be choosing a commercial term. A grace is
  bounded as a term is: by who signs, and by a roster that is signed again every day.

## Deferred

None.

## References

- `framework/internal/core/entitlement/term.go` (`TermOf`, `TermValue`, `TermState`), `roster.go` (`SubjectValue.GraceEndsAt`, `CIEntitlementValue.GraceEndsAt`), `grant.go`, `status.go`
- `framework/internal/service/entitlement/service.go` (`WithExpiryNotice`, `identify`, `authorise`), `endpoint.go` (`judgeAnswer`), `endpoint_answer.go`, `ciseat.go`, `status.go`
