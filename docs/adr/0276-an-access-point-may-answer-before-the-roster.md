# ADR 0276 — an access point may answer a machine before the roster does

- **Status**: Proposed on 2026-12-25 — implemented in the same change (`framework/internal/core/entitlement`, `framework/internal/service/entitlement`, `framework/entitlement`, `framework/connectors/ssh`), for the owner to accept or refuse before it merges; revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2026-12-25
- **Deciders**: kitsunium maintainers
- **Area**: framework
- **Need**: decision
- **Applies**: [ADR 0039](0039-extending-a-published-port-without-breaking-it.md) (a published port is extended by a sibling, never by widening)
- **Related**: [ADR 0079](0079-the-entitlement-split-x-sys-was-never-in-the-mechanism.md) (the engine this extends), [ADR 0091](0091-a-single-trust-anchor-is-a-key-with-no-way-out.md) (several keys, so one can be replaced), [ADR 0092](0092-a-possession-proof-that-cannot-name-the-key-it-is-about.md) (the bound proof), [ADR 0271](0271-a-version-refusal-says-what-it-kept-from-being-granted.md) (the version floor's refusal)

## Context

A roster is one public document. It tells every reader what the vendor says of
every machine, and it is as fresh as its last signature. A vendor that runs a
service can tell one machine its own answer, at once, and tell nobody else.

The engine reads rosters only. A product that asked such a service beside it
would have to decide for itself which of the two wins, what an outage means and
how long an answer lasts: the three questions this domain exists to settle once.

## Decision

1. **`Service.WithEndpoint(Endpoint)` names an access point.** An `Endpoint` is an
   https address, the ed25519 keys that sign its answers, in order, an optional
   installation text, and an optional transport. Its keys are not the roster's.
   Without the option nothing changes: the same requests, the same errors.

2. **The exchange is two requests under the address.** `GET <address>/challenge`
   answers `{"challenge"}`. `POST <address>/grant` sends `challenge`, `deviceId`,
   `subjectId`, `publicKey`, `signature` and, when there is one, `installation`.
   The machine signs six lines, each ended by a line feed:

   ```
   <product> licence v1 device proof
   <audience>
   <challenge>
   <deviceId>
   <subjectId>
   <installation>
   ```

   The product is `Product.Name`. The audience is the origin of the configured
   address, never something the other side sent, so a proof relayed to another
   service proves nothing there. It has one spelling: lower case, ASCII, without the
   default port and without a final slash. The SDK puts the address in that form, and
   an access point refuses any other. The last line is empty without an installation;
   the SDK neither computes that text nor reads it.

3. **The answer is an envelope, `{"keyId", "grant", "signature"}`.** The signature
   covers `<product> licence v1 grant`, a line feed and the bytes of `grant` as
   they were sent. Those bytes are a JSON document: `audience`, `challenge`,
   `subject` (`kind`, `id`, `fingerprint`), `status`, `expiresAt`, `issuedAt`,
   `validUntil`. Unknown members are ignored. `keyId` is a label for people: every
   configured key is tried.

4. **An answer counts when all of it is ours**: the signature, the audience, the
   subject, the challenge just signed, and a `validUntil` between `issuedAt` and 24
   hours after it, the lifetime of a roster. An `active` one also has to name the
   fingerprint of the key this machine presents, and that key has to prove
   possession, as with a roster.

5. **`MessageSigner` is a sibling of `Identity`**, with one method:

   ```go
   SignMessage(subject string, message []byte) (public, signature []byte, err error)
   ```

   It returns the raw public key with the signature, so both come from one read of
   the key. `Identity` stays at three methods, whose proof never leaves the
   machine. An identity without the sibling never asks the access point. An answer kept
   before it stopped signing still counts: only leaving out `WithEndpoint` ends that.
   The ssh connector implements it for ed25519 keys.

6. **The order is the access point, the last answer it signed, the roster.** The
   first that decides wins. The last answer about each subject is kept in the process and
   in the cache directory, exactly as it was sent, and is judged again at each use. Two
   identities that share a cache do not share their answers. A kept `active` answer
   serves for 24 hours at most. A kept refusal does not expire: point 8 says what ends
   it.

7. **Only a signature says no.** A signed `expired` refuses with
   `ErrLicenseExpired`, a signed `revoked` with `ErrRevoked`. Everything else is
   "cannot tell" and goes to the next in order, never a yes: a 401, 403, 429 or 5xx, a timeout, a
   redirect, a proxy's page, an answer that does not verify, a status this build
   does not know. When no roster can be read either, the error is the roster's, as
   today, and its fields say why the access point did not decide.

8. **Between a kept answer and a roster, the later word wins.** A kept refusal holds
   against every roster signed before it or at the same instant, so an outage of the
   access point does not bring back what it took away. A roster signed strictly after it
   that lists the subject lifts it, as a later answer does. A kept `active` answer gives way to a roster signed
   at the same instant or later that no longer lists the subject. A fresh answer holds
   over any roster.

   This rests on a condition, and whoever turns the option on has to meet it: **the
   roster is drawn from the same state as the access point**, and lists only the
   licenses in force. A later roster is then as good a proof as a later answer. A roster
   drawn from anything else, or from a state that lags behind, can lift a refusal
   wrongly.

9. **The roster is still read at each verification, at the same time as the access
   point is asked.** It carries the mandatory version, and reading it keeps the
   fallback fresh: the same requests as without the option, no more. The floor applies
   to an answer of the access point too, `UpdateRequiredError` carrying what it
   decided. A roster nobody could read does not undo such an answer.

10. **`Grant.Endpoint` says the access point decided**, and `Grant.Offline` that it
    was by a kept answer. The deadline is the earliest of 24 hours, `validUntil` and
    `expiresAt`.

## Consequences / Semantics

- At most two more requests per verification, and no grant is asked when no challenge
  was given. A proxy set in the environment is honoured and no redirect is followed.
- A verification takes as long as the slower of the two sources, not their sum. Each
  request is given three seconds. Measured on a simulated clock, with one origin:

  | | Without the option | With it |
  |---|---|---|
  | both answer, 0.1 s a request and 0.2 s for the roster | 0.2 s | 0.2 s |
  | the roster's origin never answers | 3 s | 3 s |
  | the access point never answers | 0.2 s | 3 s |
  | neither answers | 3 s | 3 s |
  | the access point uses up its time on both requests | 0.2 s | 6 s |

  Each further origin that does not answer adds three seconds to the roster's side, as
  it did.
- **A license is taken back at the access point.** Dropping it from the roster alone is
  no longer enough while the access point still answers `active`.
- A machine that was refused and has renewed is entitled again by the access point's
  answer or by the next roster, whichever it reads first.
- The loss of the access point's signing key lets its holder make `active` answers of 24
  hours, for as long as builds in use still accept that key. Taking it out needs a
  release, which is why there are several keys.
- The SDK knows a status and dates. No offer, price or customer has a place in the
  exchange, and a member an access point adds is ignored.
- A challenge is one line of printable ASCII, spaces included, 512 bytes at most, or it is
  not signed: the machine signs nothing whose form it does not know.
- In a CI run the access point is not asked. The CI seat still comes from the
  roster.
- A kept answer needs a clock that has not gone back before it, within two minutes.
  A frozen clock is not answered here either.
- A refusal whose write to the cache failed does not outlive the process. The failure is
  logged, and until the access point answers again the roster decides after a restart.
- What a machine keeps, its owner can erase, a refusal included. The roster is then the
  only recourse, as it was before.
- `CachedStatus` still reads the roster alone.

## Breaking changes

None for keyed literals, readers and implementers. A composite literal of `Grant`
written without field names stops compiling, which v0 allows (ADR 0040).

## Alternatives considered

- **Reusing `ProvePossession`.** It proves a key to the machine that holds it and
  returns nothing another party could check.
- **A fourth method on `Identity`.** It would break every implementation at compile
  time (ADR 0039).
- **Reading a 401 or a 403 as a refusal.** Anything on the way can send one, and an
  outage would become a revocation.
- **Skipping the roster when the access point answers.** One request less, and the
  mandatory version would be lost, with a fallback a day old when it is needed.
- **The roster before the kept answer.** The kept answer is about this machine and
  has its dates; the roster is not obliged to.
- **The keys of the roster for both.** Two machines sign, one of them online: the
  loss of the online key must not forge a roster.

## Deferred

- An answer about a CI job, in the same envelope with another `kind` of subject. Until
  then a CI run is decided as before.
- Offering the key a machine is replacing (ADR 0272) to the access point. The
  roster still accepts it.
- A mandatory version in the answer.

## References

- `framework/internal/core/entitlement/entitlement_interface.go` (`MessageSigner`)
- `framework/internal/service/entitlement/endpoint.go` (`EndpointValue`, `consultEndpoint`), `endpoint_wire.go` (the exchange), `endpoint_answer.go` (what counts), `endpoint_kept.go` (the last answer)
- `framework/connectors/ssh/sshidentity.go` (`SignMessage`)
