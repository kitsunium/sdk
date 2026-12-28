# ADR 0279 — What a skipped slide write promises

- **Status**: Proposed (2026-12-26)
- **Date**: 2026-12-26
- **Deciders**: kitsunium maintainers
- **Amends**: [ADR 0275](0275-a-session-read-records-its-slide-in-steps.md) — Decision 2 and §Consequences
- **Area**: security
- **Need**: constraint

## Context

ADR 0275 lets the file store's `Load` skip a write that would barely move the
idle window. It states what that costs in words wider than what the store
guarantees: that a session never expires later than it did and at most one step
earlier, and that a `Load` that writes nothing flushes nothing. The absolute
deadline, a write whose flush failed, and the removal of an expired record each
narrow one of those sentences.

## Decision

1. **The bound is on the skipped write.** A skipped write never makes a session
   expire later, and costs it at most one step. A session left alone after a
   `Load` that wrote nothing ends at most one step before the earlier of its
   absolute deadline and `IdleTimeout` after that `Load`, its writes having
   been flushed.

2. **A `Load` of a live session that writes nothing flushes nothing**, including
   after a write whose flush failed: the `Load` that answered `StoreUnavailable`
   left a visible record, and its retry succeeds without flushing it. A power
   cut before any other write or removal then brings the previous record back:
   earlier by the whole last slide, or later if the clock had been set back, and
   always under the absolute deadline.

3. **A `Load` that finds its record expired tries to remove it, and to flush the
   directory.** It answers `Expired` whether or not that worked: a removal or a
   flush that fails is not reported, so `Expired` does not say that the record is
   gone, nor that its removal is durable. It writes no record, and is outside
   point 2.

## Consequences / Semantics

The rest of ADR 0275 stands. No behaviour changes: the store already does this.

## Breaking changes

None.

## Alternatives considered

- **Flushing on the retry.** The store would have to remember which write was
  not made durable, for a case that already answered `StoreUnavailable` once.

## Deferred

None.

## References

- `internal/service/security/session/file_ops.go` (`Load`, `liveLocked`, `removeLocked`)
- `internal/service/security/session/slide_internal_test.go`
