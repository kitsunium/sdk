# ADR 0272 — a machine may present the key it is replacing

- **Status**: Proposed on 2026-12-24 — implemented in the same change (`framework/internal/core/entitlement`, `framework/internal/service/entitlement`, `framework/entitlement`), for the owner to accept or refuse before it merges; revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2026-12-24
- **Deciders**: kitsunium maintainers
- **Area**: framework
- **Need**: decision
- **Applies**: [ADR 0039](0039-extending-a-published-port-without-breaking-it.md) (a published port is extended by a sibling, never by widening)
- **Related**: [ADR 0092](0092-a-possession-proof-that-cannot-name-the-key-it-is-about.md) (the first sibling of `Identity`), [ADR 0091](0091-a-single-trust-anchor-is-a-key-with-no-way-out.md) (the same problem for the vendor's key)

## Context

A machine replaces its key by creating a new one and having the vendor publish
its fingerprint. Between the two the roster still names the old key. `Identity`
presents one key per subject, so from the moment the new key is in place until
the new roster arrives, `Verify` refuses with `ErrKeyMismatch` a machine that
holds both. Offline, the wait lasts as long as the cached roster.

The product cannot fix this from outside. It could present the old key first,
but it does not know which one the roster names: only the engine reads it.

## Decision

1. **`PreviousOfferer` is a sibling of `Identity`**, with one method:

   ```go
   OfferPrevious(subject string) (previous Identity, ok bool)
   ```

   `Identity` stays at three methods. An implementation that has no earlier key
   for the subject answers `(nil, false)`; one that never rotates does not
   implement the interface.

2. **The current key is always asked first.** The previous one is asked for only
   when the current key's fingerprint was read and is not the one the roster
   publishes. A current key that cannot be read refuses as before.

3. **It passes the same gates.** The previous identity's fingerprint is compared
   with the same roster entry, and it must prove possession by the same call,
   `BoundProver` included when it implements it. The subject's term and the
   roster's window are unchanged.

4. **Two refusals, told apart.** When the previous key does not match either, or
   cannot be read, the refusal is the one the current key earned:
   `ErrKeyMismatch`. When it matches and cannot be proven, the refusal is
   `ErrNoPossession`: the roster knows this key and the machine does not hold it.
   That holds whatever the previous identity itself answered: a missing private
   half reads as "no license" on some identities, and would send somebody to
   enrol a machine that is enrolled. The original answer stays in the error's
   fields.

5. **`Grant.PreviousKey` says which key answered.** It is information for the
   operator, that the roster has not caught up with a rotation. It changes
   neither the grant's authority nor its deadline.

## Consequences / Semantics

- **The roster still decides, and it names one key.** A key the vendor has
  replaced in the roster is not accepted, whichever side presents it. This opens
  no window the roster does not already grant.
- Once the new roster is read the current key matches and the previous one is
  never asked for. Deleting it then is the product's business, and so is keeping
  it until then: the SDK stores no key.
- One earlier key, not a history. The identity `OfferPrevious` returns is not asked
  for its own `OfferPrevious`, nor for `Discover`: the subject is the one already
  discovered.
- An identity that does not implement the sibling makes exactly the calls it
  made, and gets exactly the answers it got.
- The ssh connector is unchanged. A product embeds `*ssh.Identity` and
  implements `OfferPrevious` by returning `ssh.NewIdentity` over the directory where
  it moved the old pair.

## Breaking changes

None for keyed literals, readers and implementers. A composite literal of
`Grant` written without field names stops compiling, which v0 allows
(ADR 0040).

## Alternatives considered

- **A list of keys, tried in order.** It invites keeping old keys for good, and
  a rotation has two sides.
- **Two fingerprints in the roster.** It would work, and it asks every vendor to
  change what it publishes and to decide when the old one is dropped.
- **Trying the previous key on any failure of the current one.** A key that
  cannot be read, or cannot sign, is a fault to report; answering with another
  key would hide it.
- **Reading an earlier key from the ssh connector's directory.** Where a product
  keeps it is a naming convention the SDK does not own.

## Deferred

None.

## References

- `framework/internal/core/entitlement/entitlement_interface.go` (`PreviousOfferer`)
- `framework/internal/service/entitlement/service.go` (`identify`, `previousIdentity`, `matchSubject`; `provePossession` is the `(*Service).prove` of ADR 0092, asked of whichever identity matched)
