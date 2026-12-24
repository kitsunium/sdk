package token

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"

	corecrypto "github.com/kitsunium/sdk/internal/core/crypto"
	"github.com/kitsunium/sdk/internal/core/security/secret"
	coretoken "github.com/kitsunium/sdk/internal/core/security/token"
)

// NewHS256Issuer returns a JWT issuer signing with HMAC-SHA-256 under secret.
//
// HS256 is symmetric: anybody who can verify these tokens can also mint them.
// Reach for [NewES256Issuer] or [NewEdDSAIssuer] the moment the verifier is
// not the same trust domain as the issuer.
func NewHS256Issuer(secret corecrypto.Key, cfg IssuerConfig) (issuer coretoken.Issuer, err error) {
	binding, berr := bindSecret(secret)
	//: the key is validated before an issuer exists to misuse it.
	if berr != nil {
		//: propagate KeyUnsuitable.
		return nil, berr
	}
	//: build the issuer around the algorithm-bound key.
	return newJWSIssuer(binding, cfg)
}

// NewES256Issuer returns a JWT issuer signing with ECDSA P-256 + SHA-256,
// emitting the fixed-width R||S signature of RFC 7518 §3.4, always in its
// low-S form, so a token it signs has one spelling.
func NewES256Issuer(priv *ecdsa.PrivateKey, cfg IssuerConfig) (issuer coretoken.Issuer, err error) {
	binding, berr := bindP256Private(priv)
	//: curve and point are checked at construction.
	if berr != nil {
		//: propagate KeyUnsuitable.
		return nil, berr
	}
	//: build the issuer around the algorithm-bound key.
	return newJWSIssuer(binding, cfg)
}

// NewEdDSAIssuer returns a JWT issuer signing with Ed25519 (JOSE "EdDSA").
func NewEdDSAIssuer(priv ed25519.PrivateKey, cfg IssuerConfig) (issuer coretoken.Issuer, err error) {
	binding, berr := bindEd25519Private(priv, coretoken.AlgorithmEdDSA)
	//: the key length is checked at construction, not at the stdlib's panic.
	if berr != nil {
		//: propagate KeyUnsuitable.
		return nil, berr
	}
	//: build the issuer around the algorithm-bound key.
	return newJWSIssuer(binding, cfg)
}

// NewRS256Issuer returns a JWT issuer signing with RSASSA-PKCS1-v1_5 and
// SHA-256 under key, a PEM private key in PKCS #1 or PKCS #8 form.
//
// It exists for a recipient that accepts nothing else: a GitHub App proves who
// it is with an RS256 token under the key file GitHub gave it. Between two
// parties that can choose, reach for [NewEdDSAIssuer] or [NewES256Issuer].
//
// The key is a secret.Value because an *rsa.PrivateKey prints its own private
// exponent. It must be unencrypted, alone in the text, of two primes, and within the bounds of
// [NewRS256Verifier]; anything else is refused with KeyUnsuitable, which quotes
// nothing of it.
func NewRS256Issuer(key secret.Value, cfg IssuerConfig) (issuer coretoken.Issuer, err error) {
	binding, berr := bindRSAPrivate(key)
	//: the key is parsed and bounded at construction.
	if berr != nil {
		//: propagate KeyUnsuitable.
		return nil, berr
	}
	//: build the issuer around the algorithm-bound key.
	return newJWSIssuer(binding, cfg)
}

// NewHS256Verifier returns a JWT verifier bound to HMAC-SHA-256 under secret.
func NewHS256Verifier(secret corecrypto.Key, cfg VerifierConfig) (verifier coretoken.Verifier, err error) {
	binding, berr := bindSecret(secret)
	//: no verifier exists until the key is valid.
	if berr != nil {
		//: propagate KeyUnsuitable.
		return nil, berr
	}
	//: build the verifier around the algorithm-bound key.
	return newJWSVerifier(binding, cfg)
}

// NewES256Verifier returns a JWT verifier bound to ECDSA P-256 under pub.
//
// pub is validated as a curve point, not merely measured: an off-curve point
// is a documented route to key recovery (RFC 8725 §3.4).
//
// It accepts a high-S signature as well as a low-S one: RFC 7518 §3.4 does
// not require low S, and most producers emit a high s about half the time.
// Since (r, s) and (r, n−s) both verify, a token from another issuer has two
// valid spellings, so a revocation or replay list is keyed on jti, or on
// the claims, never on the token string.
func NewES256Verifier(pub *ecdsa.PublicKey, cfg VerifierConfig) (verifier coretoken.Verifier, err error) {
	binding, berr := bindP256Public(pub)
	//: no verifier exists until the key is valid.
	if berr != nil {
		//: propagate KeyUnsuitable.
		return nil, berr
	}
	//: build the verifier around the algorithm-bound key.
	return newJWSVerifier(binding, cfg)
}

// NewRS256Verifier returns a JWT verifier bound to RSASSA-PKCS1-v1_5 with
// SHA-256 under pub.
//
// It exists for issuers a relying party cannot choose the algorithm of (ADR
// 0269). pub must have an odd modulus of 2048 to 8192
// bits (RFC 7518 §3.3 sets the floor) and an odd exponent from 3 to 2^31-1; it
// is copied, so changing it afterwards changes nothing here.
func NewRS256Verifier(pub *rsa.PublicKey, cfg VerifierConfig) (verifier coretoken.Verifier, err error) {
	binding, berr := bindRSAPublic(pub)
	//: no verifier exists until the key is valid.
	if berr != nil {
		//: propagate KeyUnsuitable.
		return nil, berr
	}
	//: build the verifier around the algorithm-bound key.
	return newJWSVerifier(binding, cfg)
}

// NewEdDSAVerifier returns a JWT verifier bound to Ed25519 under pub.
func NewEdDSAVerifier(pub ed25519.PublicKey, cfg VerifierConfig) (verifier coretoken.Verifier, err error) {
	binding, berr := bindEd25519Public(pub, coretoken.AlgorithmEdDSA)
	//: no verifier exists until the key is valid.
	if berr != nil {
		//: propagate KeyUnsuitable.
		return nil, berr
	}
	//: build the verifier around the algorithm-bound key.
	return newJWSVerifier(binding, cfg)
}
