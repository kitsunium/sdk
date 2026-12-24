# ADR 0269 — RS256 has a verifier and an issuer, each with one key type

- **Status**: Proposed on 2026-12-24 — implemented in the same change (`internal/service/security/token/rs256.go`, `internal/service/security/token/rsa_private.go`, `internal/service/crypto/key/jwk/rsa.go`, `pkg/v1/security/token`), revised the same day to add the issuer, for the owner to accept or refuse before it merges; revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2026-12-24
- **Deciders**: kitsunium maintainers
- **Area**: security
- **Need**: decision
- **Amends**: [ADR 0042](0042-sdk-token-domain.md) (RSA refused at parse time, no RS256), [ADR 0014](0014-sdk-transform-crypto-ports-config-topology.md) §Out of scope (RSA — for RS256 tokens only)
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

Signing has a narrower one. An issuer that chooses its own algorithm should
choose ES256 or EdDSA: smaller keys, smaller signatures and no padding to get
wrong. But a GitHub App does not choose. It proves who it is with a JWT it signs
itself, in RS256 alone, under a PEM file GitHub generated
(kitsunium/sdk#1717). Without an issuer here, each such application hand-writes
one around a private key.

## Decision

1. **`token.NewRS256Verifier(pub *rsa.PublicKey, cfg VerifierConfig)`** joins the
   constructor set. It takes no `alg`: like every other constructor it accepts
   the one Go type its algorithm uses, so an RSA public key still cannot reach
   the HMAC path. The token's header is compared with the binding and refused on
   a mismatch, before any key is used: an HS256 token keyed by the published RSA
   key is `AlgorithmMismatch`, and `none` is `AlgorithmNone`.

2. **`token.NewRS256Issuer(key secret.Value, cfg IssuerConfig)`** signs. It takes
   no `alg` either. Its key is the PEM text, in a `secret.Value`, and not an
   `*rsa.PrivateKey` as symmetry with `NewES256Issuer` would have it: that type
   prints its private exponent under `%v`, and the caller would have to parse the
   file first, with errors of its own to keep quiet. The text holds one
   unencrypted key, PKCS #1 (`RSA PRIVATE KEY`, what GitHub hands out) or PKCS #8
   (`PRIVATE KEY`). Anything else is `KeyUnsuitable`: another label, an encrypted
   key, a second block, text before or after the key, a first block that cannot be
   read, which `encoding/pem` skips in silence. So is a key of more than two
   primes, whose consistency `crypto/rsa` does not check. The errors of `encoding/pem` and
   `crypto/x509` are dropped, so no refusal holds a byte of the input.

3. **An RSA key is bounded, wherever it comes from and whichever half it is**: a modulus that is an odd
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
   scheme enters the `crypto/sign` registry: RSA is here for the tokens of parties
   that offer nothing else, and is not a scheme to pick for anything new.

## Consequences

- A published key set mixing RSA with EC keys is now readable. A set carrying a
  family this package still does not model is refused whole, as before.
- The bound on a decoded signature rises from 256 to 1024 octets, the length of
  a signature under the widest modulus. HS256's stack buffer grows with it, and
  the allocation-free path still allocates nothing.
- `ParseJWK` still refuses an RSA key carrying `d`: the issuer reads PEM, and a
  private JWK has no demand.
- An RS256 token under a 2048-bit key costs about thirty times an ES256 one to
  issue (`BENCH.md`). An application token lives minutes and is minted once per
  lifetime.
- PKCS #1 v1.5 has a history of verifiers that parsed the padding leniently.
  `crypto/rsa` rebuilds the expected encoding and compares it whole, so there is
  no padding parser here to be lenient.
- `framework/entitlement` keeps its own verifier for now. Moving it onto this
  one is a follow-up, left out because that package is being changed separately.

## Breaking changes

None that stops a build. A caller that matched `JWKUnsupportedKeyType` to detect
an RSA key no longer sees it for a public one.

## Alternatives considered

- **Verify only.** This record's first form, before the GitHub App case was
  weighed: the one recipient that needs an RS256 signature accepts no other.
- **`NewRS256Issuer(priv *rsa.PrivateKey, …)`, with a PEM loader beside it.**
  Refused: two functions for one need, and between them a value that prints the
  key. A caller holding an `*rsa.PrivateKey` marshals it to PKCS #8.
- **Accept an encrypted PEM with a passphrase.** Refused: the RFC 1421 scheme is
  broken and `crypto/x509` deprecated it. A secret store holds the key.
- **PS256 at the same time.** Refused for now: neither provider that motivates
  this change offers it. It would be another constructor, not a parameter.
- **Accept 1024-bit moduli for old issuers.** Refused: RFC 7518 §3.3 says MUST.
- **Skip an unusable RSA member instead of refusing the set.** Refused: a set
  that silently holds fewer keys than were published is what ADR 0042 forbade.
  A client that must live with such a set reads it member by member
  ([ADR 0270](0270-an-openid-connect-client-is-a-relying-party-and-nothing-else.md)).

## Deferred

- PS256, ES384 and ES512.
- `framework/entitlement` on the public verifier.

## References

- RFC 7518 §3.3 (RS256), §6.3.1 (RSA public keys), §2 (Base64urlUInt)
- RFC 8017 §8.2, §A.1.2 (RSASSA-PKCS1-v1_5, the PKCS #1 key), RFC 5958 and RFC 7468
  §10 (PKCS #8 and its label)
- RFC 7638 §3.1 (the thumbprint example the test checks)
- RFC 8725 §2.1, §3.1 (algorithm confusion)
- OpenID Connect Core 1.0 §2, §15.1 (RS256)
- <https://github.com/login/oauth/.well-known/openid-configuration>,
  <https://gitlab.com/.well-known/openid-configuration>
- <https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/generating-a-json-web-token-jwt-for-a-github-app>
