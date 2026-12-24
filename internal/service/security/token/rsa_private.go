package token

import (
	"bytes"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"

	"github.com/kitsunium/sdk/internal/core/security/secret"
)

const (
	// pemPKCS1 is the PEM label of a PKCS #1 private key (RFC 8017 §A.1.2),
	// which is the form GitHub hands an application its key in.
	pemPKCS1 string = "RSA PRIVATE KEY"
	// pemPKCS8 is the PEM label of an unencrypted PKCS #8 key (RFC 7468 §10).
	pemPKCS8 string = "PRIVATE KEY"
)

// bindRSAPrivate reads a PEM private key and returns the RS256 signing binding.
//
// The key arrives in a secret.Value and leaves in the binding: at no point does
// the caller hold an *rsa.PrivateKey, which prints its own exponent. The errors
// of encoding/pem and crypto/x509 are dropped, not wrapped, so no byte of the
// input reaches one of this package's.
func bindRSAPrivate(key secret.Value) (binding rs256Signing, err error) {
	block, rest := pem.Decode(key.Reveal())
	//: a path, a base64 body with no label, an empty secret.
	if block == nil {
		//: refuse at construction.
		return rs256Signing{}, keyUnsuitable("RS256 signing needs a PEM private key")
	}
	//: which of two keys was meant is not guessed.
	if len(bytes.TrimSpace(rest)) != 0 {
		//: refuse at construction.
		return rs256Signing{}, keyUnsuitable("the PEM text holds something after the private key")
	}
	private, ok := parseRSAPrivate(block)
	//: encrypted, a public key, a certificate, an EC key, a damaged key.
	if !ok {
		//: refuse at construction.
		return rs256Signing{}, keyUnsuitable("the PEM block is not an unencrypted PKCS #1 or PKCS #8 RSA private key")
	}
	//: the bounds a verifier holds the public half to: a key it would refuse
	//: must not sign.
	if _, berr := bindRSAPublic(&private.PublicKey); berr != nil {
		//: KeyUnsuitable, naming the bounds.
		return rs256Signing{}, berr
	}
	//: bound.
	return rs256Signing{key: private}, nil
}

// parseRSAPrivate reads the DER of a labelled block. crypto/x509 checks that the
// primes, the exponents and the modulus are one key.
func parseRSAPrivate(block *pem.Block) (key *rsa.PrivateKey, ok bool) {
	//: RFC 1421 headers announce an encrypted body, whatever the label says.
	if len(block.Headers) != 0 {
		//: decrypting it is the application's business.
		return nil, false
	}
	//: the label says which structure follows; it is not guessed either.
	switch block.Type {
	//: RFC 8017 §A.1.2.
	case pemPKCS1:
		parsed, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		//: the cause is dropped by the caller.
		return parsed, err == nil
	//: RFC 5958 §2.
	case pemPKCS8:
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		private, isRSA := parsed.(*rsa.PrivateKey)
		//: an EC or an Ed25519 key signs with another constructor.
		return private, err == nil && isRSA
	//: "ENCRYPTED PRIVATE KEY", "EC PRIVATE KEY", "PUBLIC KEY", a certificate.
	default:
		//: not a key this constructor signs with.
		return nil, false
	}
}
