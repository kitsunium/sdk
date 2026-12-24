package token

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"

	coretoken "github.com/kitsunium/sdk/internal/core/security/token"
)

// rs256Verifying is RSASSA-PKCS1-v1_5 verification with SHA-256.
//
// There is no signing half: the SDK verifies the tokens of issuers that offer
// nothing but RS256 and mints none of its own (ADR 0269).
type rs256Verifying struct {
	// key is the public key; its modulus and exponent are bounded at
	// construction.
	key *rsa.PublicKey
}

// algorithm reports RS256.
func (rs256Verifying) algorithm() coretoken.Algorithm {
	//: fixed at the type.
	return coretoken.AlgorithmRS256
}

// verify reports whether sig is a valid RS256 signature over input.
func (b rs256Verifying) verify(input, sig []byte) bool {
	digest := sha256.Sum256(input)
	//: crypto/rsa requires a signature of exactly the modulus's length and
	//: rebuilds the whole encoded message rather than parsing it, which is
	//: what refuses a forged padding.
	return rsa.VerifyPKCS1v15(b.key, crypto.SHA256, digest[:], sig) == nil
}
