# ADR 0268 — an accepted roster can be handed on without its cache file

- **Status**: Proposed on 2026-12-23 — implemented in the same change (`framework/internal/service/entitlement/verified_bundle.go`, `framework/entitlement`), for the owner to accept or refuse before it merges; revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2026-12-23
- **Deciders**: kitsunium maintainers
- **Area**: framework
- **Need**: decision
- **Related**: [ADR 0079](0079-the-entitlement-split-x-sys-was-never-in-the-mechanism.md) (the engine this extends), [ADR 0074](0074-what-a-public-alias-may-point-at.md) (a method reaches consumers through the alias), [ADR 0091](0091-a-single-trust-anchor-is-a-key-with-no-way-out.md) (key rotation)

## Context

`Verify` authenticates a signed roster and returns a `Grant`. The signed bytes
themselves went to one place, the cache file. Writing that file is best effort:
a directory that cannot be written, or a cache guard held by another process,
costs a log line and never the verification. That stays.

A caller that starts a child process may need to give it the roster, so the
child can verify it for itself. The only copy such a caller could read was the
cache file, which is absent, or older than the roster just accepted, in exactly
those two cases. The verification had succeeded and its evidence was out of
reach.

## Decision

1. **`Service` gains `LastVerifiedBundle() (raw []byte, ok bool)`.** It returns
   the published bytes, unchanged, of the roster this Service last accepted in
   this process; `(nil, false)` until there is one.

2. **Accepted, not received.** The bytes are recorded after the last refusal a
   roster can meet: the signature, the window, and the comparison with what is
   already known. A document refused by any of them neither fills the value nor
   replaces it. The offline fallback records what it read back from the cache,
   once it has authenticated it again.

3. **Accepted is about the roster, not the grant.** A roster that revokes this
   machine, or asks for a newer version, is recorded although `Verify` returns
   an error. It is the vendor's current statement; keeping the previous one
   would hand a child the roster the revocation replaced.

4. **It never goes back.** A roster issued before the one held is dropped, which
   covers two verifications finishing out of order and a cache older than what
   this process fetched. At an equal instant the later bytes win only when they
   are the same statement, possibly signed again under a new key during a
   rotation; another statement leaves the one held in place.

5. **The caller owns what it gets.** Each call returns a copy. The value lives on
   the `Service`, behind its own mutex, as the in-process mark does; the
   `With…` setters modify their receiver and copy nothing, so they leave it
   alone.

## Consequences / Semantics

- A `Service` holds one bundle in memory, at most the 4 MiB an artefact may
  weigh, and each call copies it.
- The value carries no judgement about the present. Its window can close after
  it was accepted, and `WithAnchors` does not re-judge it. Whoever receives the
  bytes verifies them in full, with its own anchors and clock.
- What `Verify` acts on is unchanged, so the two can differ. The offline
  fallback, or a `Service` with no cache directory, can act on a roster that is
  older than the one held, or that says something else at the same instant. The
  accessor still returns the one held.
- The cache, the log lines, the errors and the fields of `Grant` are unchanged.

## Breaking changes

None. One method is added to a concrete type.

## Alternatives considered

- **A `Grant` field.** A grant is a small value that callers store and compare,
  and a refusal returns none, which would lose the roster of point 3.
- **Failing `Verify` when the cache cannot be written.** It would refuse a
  machine for a full disk, which this domain has never done.
- **A path to the cache file.** The file is what is missing.
- **A callback on acceptance.** It would run the caller's code inside a
  verification, and every caller would have to store the bytes itself.

## Deferred

None.

## References

- `framework/internal/service/entitlement/verified_bundle.go` (`LastVerifiedBundle`, `keepVerifiedBundle`)
- `framework/internal/service/entitlement/service.go` (`rosterFrom`), `framework/internal/service/entitlement/cache.go` (`cachedRoster`, `rememberRoster`)
