# ADR 0281 — a grant may list its rights and its number of seats

- **Status**: Proposed on 2026-12-27 — implemented in the same change (`framework/internal/core/entitlement`, `framework/internal/service/entitlement`, `framework/entitlement`), for the owner to accept or refuse before it merges; revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2026-12-27
- **Deciders**: kitsunium maintainers
- **Area**: framework
- **Need**: decision
- **Related**: [ADR 0276](0276-an-access-point-may-answer-before-the-roster.md) (the signed answer this extends), [ADR 0264](0264-a-ci-seat-names-its-forge-and-trusts-only-a-signed-issuer.md) (the CI seat), [ADR 0271](0271-a-version-refusal-says-what-it-kept-from-being-granted.md) (the grant beside a version refusal), [ADR 0280](0280-a-term-may-be-followed-by-a-signed-grace.md) (`Grant` stays comparable)

## Context

A license is valid or it is not. A vendor whose licenses do not all open the same things,
or do not all cover the same number of people, has nowhere signed to say so.

The SDK can carry both without knowing what they mean: a right is a text the vendor and
the product agree on, and a number of seats is a number.

## Decision

1. **The signed answer of an access point may carry `rights`, a list of texts, and
   `seats`, a whole number.** The roster carries neither, and its format does not change.

2. **`Grant.HasRight(name)` answers for one right**, compared byte for byte. `Grant.Rights`
   is the list, and its `Names` also says whether there is one. `Grant.Seats` is the number.

3. **What each case gives:**

   | Case | `HasRight` | `Seats` |
   |---|---|---|
   | no `rights` in the answer | every right | as signed |
   | a list | the names in it, no other | as signed |
   | an empty list, or `null` | none | as signed |
   | a list that cannot be read, even in part | none | as signed |
   | a right the product does not know | granted if asked by that name, and changes nothing for the others | as signed |
   | `seats` absent, `null`, not a whole number, zero or less | as above | 0 |
   | a grant the roster decided | every right | 0 |
   | a CI seat | every right | 0 |
   | the zero grant beside a refusal | none | 0 |

4. **A list that cannot be read refuses rights, not the license.** The answer stays the
   one that decides. Dropping it as malformed would let the roster decide, which has no
   list, and so would grant everything.

5. **Zero seats means "not known"**, never "none allowed" or "no limit". The SDK counts no
   seat and refuses nobody for one.

6. **The SDK knows no name of a right, no offer and no price.**

## Consequences / Semantics

- **Nobody loses anything on the day this is adopted.** An access point that signs no list
  leaves every right, and a build that predates the members ignores them.
- **The source matters to a product that sells by right.** `Grant.Endpoint` says whether
  the access point decided; a grant that the roster decided has no list, whatever the
  access point would have signed. What to open then is the product's decision.
- **A kept answer keeps its list**, and is judged again at each use.
- `UpdateRequiredError.Grant` carries the rights and the seats like the rest of a grant.
- `CachedStatus` reads the roster, so `Status` has neither.
- An empty name in a list is left out, and is never granted by a list. A repeated name
  counts once.
- `HasRight` does not look at the deadline. A right lasts as long as its grant.
- A name is a contract between the vendor and the builds already installed: renaming one
  takes it away from them.

## Breaking changes

None for keyed literals and for readers: two fields, a method, a type and a function are
added. A `Grant` literal written without field names stops compiling, which v0 allows
(ADR 0040). `Grant` stays comparable, and two lists are equal when they hold the same names.

## Alternatives considered

- **A slice of texts in `Grant`.** `Grant` would no longer compare with `==`, which
  installed code may do, and a nil slice and an empty one, which mean opposite things here,
  are easily confused.
- **Refusing the whole answer when the list is wrong.** See decision 4.
- **Refusing the license when the list is wrong.** A mistake in one member would stop
  every customer at once.
- **An empty list that grants everything.** A vendor could then not sign a license that
  opens no named right.
- **Rights in the roster.** The roster is public: it would publish what each customer has.
- **Counting the seats here.** The verifier sees one machine. Only who signs sees them all.

## Deferred

None.

## References

- `framework/internal/core/entitlement/rights.go` (`RightsValue`, `NewRightsValue`), `grant.go` (`HasRight`, `Rights`, `Seats`)
- `framework/internal/service/entitlement/endpoint_answer.go` (`readRights`, `readSeats`), `endpoint.go` (`judgeAnswer`)
