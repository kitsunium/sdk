# ADR 0273 — a license status can be read without the network, and authorises nothing

- **Status**: Proposed on 2026-12-24 — implemented in the same change (`framework/internal/core/entitlement`, `framework/internal/service/entitlement`, `framework/entitlement`), for the owner to accept or refuse before it merges; revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2026-12-24
- **Deciders**: kitsunium maintainers
- **Area**: framework
- **Need**: decision
- **Related**: [ADR 0079](0079-the-entitlement-split-x-sys-was-never-in-the-mechanism.md) (the engine this extends), [ADR 0268](0268-an-accepted-roster-can-be-handed-on-without-its-cache-file.md) (the bytes, for another process), [ADR 0272](0272-a-machine-may-present-the-key-it-is-replacing.md) (which key is looked up)

## Context

A product shows when a license ends: in a status command, in an "about" page, in
a reminder a few days before the date. `Verify` was the only way to learn it,
and it is the wrong tool for that. It asks the network first, so an offline
machine waits for every origin to time out. It proves possession, which on some
key stores prompts somebody. It returns a grant, whose deadline is at most a day
away and says nothing about the license's own term.

The answer is already on the machine, in the signed roster the last online
verification cached. Reading that file from outside would mean repeating the
signature, the window and the clock checks in every product.

## Decision

1. **`Service` gains `CachedStatus(now time.Time) (Status, error)`.** `Status`
   holds the subject, its own term (`ExpiresAt`, zero when it has none), when
   the roster was signed and when it closes (`RosterIssuedAt`,
   `RosterExpiresAt`), and the version floor it mandates (`RequiredVersion`).

2. **It is not a grant.** Nothing in this package accepts a `Status`, and it has
   no `Expired`. `Verify` stays the only gate.

3. **The service itself uses no network, writes nothing and asks for no proof.**
   It makes no request, and creates or modifies no file, lock file and directory
   included. It does call the `Identity` the caller supplied: `Discover`,
   `Fingerprint`, and `OfferPrevious` when that one offers another key. Nothing
   in that contract stops an implementation from reading the network, writing a
   file or using a private key, so what those methods do stays their author's.

4. **The same checks, not a copy of them.** The file is read under the same size
   cap. The signature is verified on each call, against the anchors `Verify`
   uses, then the roster's window, the clock against the newest signed instant
   known, the subject's term and the fingerprint. `Verify` and `CachedStatus`
   call the same functions; `Verify` then asks for the proof.

5. **`Status` says what the roster says of the key this machine NAMES.** Not that
   the machine holds it: that is the proof `CachedStatus` does not ask for, so
   `ErrNoPossession` is never among its errors.

6. **`RosterIssuedAt` is the signed date, not the file's.** A file's modification
   time can be set by anybody and changes with a copy or a restore. The signed
   date is when the vendor signed the roster: it identifies the roster and gives
   the age of the answer. It does not say when this machine last verified online,
   since the cached file can have been copied from another machine.

7. **One error per situation, and two are new.** `ErrRosterNotCached`: nothing is
   cached, because no verification has succeeded online here or no cache is
   configured. `ErrRosterCacheUnreadable`: something is there and is not a
   readable roster. The next online verification tries to replace it; a path or a
   permission that prevents the write has to be repaired by hand. The others keep their meaning: `ErrRosterUnsigned`,
   `ErrRosterStale`, `ErrClockRegressed`, `ErrRevoked`, `ErrLicenseExpired`,
   `ErrKeyMismatch`, and `ErrNoLicense` or `ErrAmbiguousLicense` from the
   identity. An error comes with a zero `Status`.

   `Verify` returns neither new error, so nothing changes for a caller that maps
   its refusals. `ErrRosterUnreachable` was not reused: it means no origin
   answered, and none was asked.

8. **Nothing is judged that the caller did not ask.** A build below the floor gets
   a `Status` with the floor in it.

## Consequences / Semantics

What a `Status` guarantees: the vendor signed what it reports, and the roster's
window was open at the instant given.

What it does not:

- **The caller's `Identity` is not bounded.** An implementation that asks a
  server for its public key makes this call wait for that server. One that has to
  answer offline and without a prompt has to do so in `Discover`, `Fingerprint`
  and `OfferPrevious`.
- **The local clock is not checked against the network.** Only the signed
  instants already known to this machine are used: the cached roster's, and those
  this process authenticated. `WithTimeServers` does not apply here.
- **A revocation newer than the cache is not seen.** The roster's window bounds
  how old the answer can be, one day at most.
- **`ErrRevoked` covers a subject that was never listed.** A roster does not tell
  the two apart.
- **No CI seat.** It needs a token from the network, so a runner without a key
  gets `ErrNoLicense`.
- **The file is what is read.** When the last verification could not write it, the
  status is the previous roster's, or `ErrRosterNotCached`.
- **On Windows, the read takes no lock.** `Verify` takes one there, and that can
  create the lock file. A refresh that lands exactly during a status read may
  therefore fail to replace the cache. It is logged, and the next verification
  tries again.

## Breaking changes

None. One method, one type, two sentinels and their codes are added.

## Alternatives considered

- **An offline option on `Verify`.** It would return a grant from a call that
  proved nothing, or prompt for a proof to print a date.
- **Extending `Grant` with the term.** The network and the proof would stay in
  the way, and an expired license returns no grant to read it from.
- **Returning the `Status` beside `ErrLicenseExpired`.** The one case where a
  caller would like both. It would make a refused status look like a usable one;
  the error already says what a reminder has to say.
- **Parsing `LastVerifiedBundle` in the product.** It is empty in a process that
  has not verified, which is the process that prints a status.

## Deferred

None.

## References

- `framework/internal/core/entitlement/status.go` (`StatusValue`)
- `framework/internal/service/entitlement/status.go` (`CachedStatus`)
- `framework/internal/service/entitlement/service.go` (`identify`), `framework/internal/service/entitlement/cache.go` (`judgeClock`, `readCappedFile`)
