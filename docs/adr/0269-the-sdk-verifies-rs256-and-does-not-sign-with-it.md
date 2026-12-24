# ADR 0269 — the SDK verifies RS256 and does not sign with it

- **Status**: Proposed on 2026-12-24 — implemented in the same change (`internal/service/security/token/rs256.go`, `internal/service/crypto/key/jwk/rsa.go`, `pkg/v1/security/token`), for the owner to accept or refuse before it merges; revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2026-12-24
- **Deciders**: kitsunium maintainers
- **Area**: security
- **Need**: decision
- **Amends**: [ADR 0042](0042-sdk-token-domain.md) (RSA refused at parse time, no RS256 verifier), [ADR 0014](0014-sdk-transform-crypto-ports-config-topology.md) §Out of scope (RSA — for verification only)
- **Related**: [ADR 0158](0158-distribution-mechanisms-are-the-frameworks-not-the-sdks.md) §2 (the CI seat's own RS256), [ADR 0270](0270-an-openid-connect-client-is-a-relying-party-and-nothing-else.md) (the first consumer)

## Context

ADR 0042 refused RSA for want of a demand: no signer was registered, and an RSA
primitive for JWT alone would have put it in the wrong place. It recorded the
price — one RSA member refuses a whole published JWK Set.

The demand is now concrete, and it comes from the verifying side. A relying
party does not choose the algorithm of the identity provider it trusts, and
RS256 is the one OpenID Connect Core §15.1 requires every provider to support
and §2 makes the default. GitHub and GitLab both advertise RS256 alone in their
discovery documents (read on 2026-12-23). Without it the SDK can verify neither,
and a consumer hand-writes a parser of attacker-controlled input — which the
framework already had to do once, for its CI seat.

Signing has no such argument. An issuer built on this SDK chooses its own
algorithm, and ES256 and EdDSA have smaller keys, smaller signatures and no
padding to get wrong.

## Decision

1. **`token.NewRS256Verifier(pub *rsa.PublicKey, cfg VerifierConfig)`** joins the
   constructor set. It takes no `alg`: like every other constructor it accepts
   the one Go type its algorithm uses, so an RSA public key still cannot reach
   the HMAC path. The token's header is compared with the binding and refused on
   a mismatch, before any key is used: an HS256 token keyed by the published RSA
   key is `AlgorithmMismatch`, and `none` is `AlgorithmNone`.

2. **There is no `NewRS256Issuer`.** The SDK signs nothing with RSA. The request
   for signing (kitsunium/sdk#1717) stays open and is decided on its own.

3. **An RSA key is bounded, wherever it comes from**: a modulus that is an odd
   integer of 2048 to 8192 bits, an exponent that is an odd integer from 3 to
   2^31−1. RFC 7518 §3.3 sets the floor. The ceiling bounds the arithmetic a
   published key can make a verifier do; the exponent's fits an `int` on every
   platform, which is where `crypto/rsa` keeps it. These are the bounds
   `framework/internal/service/entitlement` already applies to its CI keys.

4. **`ParseJWK` and `ParseJWKSet` accept a public RSA key** (RFC 7518 §6.3.1).
   `n` and `e` are minimal Base64urlUInt values: a leading zero octet is
   refused, so one key has one spelling and one RFC 7638 thumbprint. A key
   carrying `d` is refused as `UNSUPPORTED_KEY_TYPE` rather than stripped, since
   the key returned would not be the one the caller loaded. A key outside the
   bounds is a new code, `0.3.42.12` `OUT_OF_BOUNDS`.

5. **An RSA JWK binds RS256 and nothing else.** One whose `alg` says PS256 or
   RS512 is refused with `KeyUnsuitable`, as an `alg` contradicting the key type
   already was.

6. **The primitive is `crypto/rsa`, called where the token is verified.** No RSA
   scheme enters the `crypto/sign` registry: that registry pairs a signer with a
   verifier, and there is no signer.

## Consequences

- A published key set mixing RSA with EC keys is now readable. A set carrying a
  family this package still does not model is refused whole, as before.
- The bound on a decoded signature rises from 256 to 1024 octets, the length of
  a signature under the widest modulus. HS256's stack buffer grows with it, and
  the allocation-free path still allocates nothing.
- PKCS #1 v1.5 has a history of verifiers that parsed the padding leniently.
  `crypto/rsa` rebuilds the expected encoding and compares it whole, so there is
  no padding parser here to be lenient.
- `framework/entitlement` keeps its own verifier for now. Moving it onto this
  one is a follow-up, left out because that package is being changed separately.

## Breaking changes

None that stops a build. A caller that matched `JWKUnsupportedKeyType` to detect
an RSA key no longer sees it for a public one.

## Alternatives considered

- **Sign with RS256 too, for symmetry.** Refused: it would add a private-key type
  to guard and a registry entry to freeze for a need nobody has shown.
- **PS256 at the same time.** Refused for now: neither provider that motivates
  this change offers it. It would be another constructor, not a parameter.
- **Accept 1024-bit moduli for old issuers.** Refused: RFC 7518 §3.3 says MUST.
- **Skip an unusable RSA member instead of refusing the set.** Refused: a set
  that silently holds fewer keys than were published is what ADR 0042 forbade.
  A client that must live with such a set reads it member by member
  ([ADR 0270](0270-an-openid-connect-client-is-a-relying-party-and-nothing-else.md)).

## Deferred

- Signing with RSA: kitsunium/sdk#1717.
- PS256, ES384 and ES512.
- `framework/entitlement` on the public verifier.

## References

- RFC 7518 §3.3 (RS256), §6.3.1 (RSA public keys), §2 (Base64urlUInt)
- RFC 7638 §3.1 (the thumbprint example the test checks)
- RFC 8725 §2.1, §3.1 (algorithm confusion)
- OpenID Connect Core 1.0 §2, §15.1 (RS256)
- <https://github.com/login/oauth/.well-known/openid-configuration>,
  <https://gitlab.com/.well-known/openid-configuration>
