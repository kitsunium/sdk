package token

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"

	coretoken "github.com/kitsunium/sdk/internal/core/security/token"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

// rs256Signing is RSASSA-PKCS1-v1_5 signing with SHA-256, for a recipient that
// accepts nothing else (ADR 0269).
type rs256Signing struct {
	// key is the private key, parsed and bounded at construction. It has no
	// other reference: nobody can change or print it.
	key *rsa.PrivateKey
}

// algorithm reports RS256.
func (rs256Signing) algorithm() coretoken.Algorithm {
	//: fixed at the type.
	return coretoken.AlgorithmRS256
}

// sign hashes input with SHA-256 and emits a signature as long as the modulus.
func (b rs256Signing) sign(input []byte) (sig []byte, err error) {
	digest := sha256.Sum256(input)
	sig, serr := rsa.SignPKCS1v15(rand.Reader, b.key, crypto.SHA256, digest[:])
	//: the key was validated, so only a fault of this host is left.
	if serr != nil {
		//: the cause is dropped: nothing derived from the key goes in an error.
		return nil, errs.Wrap(coretoken.IssueFailed, errs.WrapParams{},
			errs.String("detail", "crypto/rsa did not sign"))
	}
	//: the whole signature, never shortened (RFC 8017 §8.2.1).
	return sig, nil
}

// rs256Verifying is RSASSA-PKCS1-v1_5 verification with SHA-256.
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
