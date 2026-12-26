# ADR 0275 — A session read records its slide in steps

- **Status**: Accepted on 2026-12-25 — implemented in the same change (`internal/service/security/session`); revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2026-12-25
- **Deciders**: kitsunium maintainers
- **Amends**: [ADR 0045](0045-sdk-session-domain.md) §D4 and §D5 — on the file store, a `Load` refreshes the idle window once per step, no longer every time
- **Area**: security
- **Need**: decision
- **Related**: [ADR 0073](0073-session-waits-are-abandonable.md) (the two waits before the section, unchanged)

## Context

ADR 0045 has every `Load` slide the idle window, and the file store records each
slide: it seals the record, publishes it and flushes the directory. Two reads a
moment apart therefore write two records whose deadlines are a moment apart.

## Decision

1. **The file store skips a write that would barely move the window.** A `Load`
   writes the record when the recorded instant would move by at least one step:
   the smaller of one minute and a tenth of `IdleTimeout`. The tenth keeps a
   short window alive while it is read.

2. **A skipped write never makes a session expire later, and costs it at most one
   step.**
   A `Load` that writes nothing leaves the deadline where the last write put it,
   less than one step before the one it would have written. A clock set back
   still moves the recorded instant back at once: skipping that write would
   leave a later deadline.

3. **The value `Load` returns carries the recorded deadline.** `ExpiresAt` is
   when the store will end the session and `LastSeen` when the window last slid,
   as both already said. A value announcing the skipped slide would promise up
   to a step more than the store keeps.

4. **Nothing else moves.** `Load` still runs under the exclusive lock, still
   drops an expired record, and `Save`, `Regenerate` and `Destroy` write as
   before. The memory store slides on every `Load`: it has no write to skip.

## Consequences / Semantics

- A session left alone after a `Load` that wrote nothing ends at most one step
  before the earlier of its absolute deadline and `IdleTimeout` after that
  `Load`: one minute for a window of ten minutes or more, a tenth of it below.
- A reader that comes back at least every nine tenths of the window keeps the
  session alive, up to the absolute ceiling.
- A `Load` that writes nothing flushes nothing either, including after a write
  whose flush failed: the `Load` that answered `StoreUnavailable` left a visible
  record, and its retry succeeds without flushing it. A power cut before any
  other write or removal then brings the previous record back: earlier by the
  whole last slide, or later if the clock had been set back, and always under
  the absolute deadline.

## Breaking changes

No signature changes. The end of an idle session moves earlier by at most a step
on the file store, and `LastSeen` and `ExpiresAt` may repeat from one `Load` to
the next.

## Alternatives considered

- **A setting for the step.** Nobody has asked for another value, and a field can
  be added later without breaking a caller.
- **Returning the slid deadline.** Refused by decision 3.
- **A fixed step of a minute.** It would end a session whose window is shorter
  than a minute while it is in use.
- **A shared lock for a `Load` that writes nothing.** Whether it writes is known
  only once the record is read, and `Load` also drops an expired record.

## Deferred

None.

## References

- `internal/service/security/session/window.go` (`advances`), `file_ops.go` (`Load`)
- `internal/service/security/session/slide_internal_test.go`
