package oidc

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"

	"github.com/kitsunium/sdk/internal/core/security/secret"
)

const (
	// randomLen is how many random octets a state, a nonce or a verifier is made
	// of: 256 bits, the entropy RFC 7636 §7.1 asks of a verifier.
	randomLen int = 32
	// minUnguessableLen is the shortest state or nonce accepted from a caller:
	// 128 bits in base64url, the floor of RFC 6749 §10.10.
	minUnguessableLen int = 22
	// maxUnguessableLen bounds what is put in a URL.
	maxUnguessableLen int = 512
	// minVerifierLen and maxVerifierLen are RFC 7636 §4.1's bounds.
	minVerifierLen int = 43
	// maxVerifierLen is the other end of RFC 7636 §4.1's range.
	maxVerifierLen int = 128
	// unreserved is RFC 3986 §2.3's set, the alphabet of a code verifier.
	unreserved string = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~"
)

// NewState returns a fresh state: 256 random bits, base64url.
func NewState() string {
	//: one generator for the three values.
	return randomText()
}

// NewNonce returns a fresh nonce: 256 random bits, base64url.
func NewNonce() string {
	//: one generator for the three values.
	return randomText()
}

// NewCodeVerifier returns a fresh PKCE code verifier (RFC 7636 §4.1): 256
// random bits, 43 characters.
func NewCodeVerifier() secret.Value {
	//: a secret until the exchange, unlike the state and the nonce.
	return secret.FromString(randomText())
}

// randomText renders randomLen octets from the operating system.
func randomText() string {
	raw := make([]byte, randomLen)
	//: crypto/rand.Read never fails: it ends the process when the system has no
	//: entropy, so there is no short read to report.
	_, _ = rand.Read(raw)
	//: every character is an RFC 7636 unreserved one.
	return base64.RawURLEncoding.EncodeToString(raw)
}

// challengeOf derives the S256 code challenge (RFC 7636 §4.2).
func challengeOf(verifier string) string {
	digest := sha256.Sum256([]byte(verifier))
	//: BASE64URL-ENCODE(SHA256(ASCII(code_verifier))).
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

// checkUnguessable refuses a state or a nonce too short to be unguessable.
func checkUnguessable(parameter, value string) error {
	//: length is all that can be judged from the outside.
	if len(value) < minUnguessableLen || len(value) > maxUnguessableLen {
		//: the value is not quoted.
		return parameterInvalid(parameter, "it must be 22 to 512 characters")
	}
	//: usable.
	return nil
}

// checkVerifier holds a code verifier to RFC 7636 §4.1.
func checkVerifier(verifier string) error {
	//: a provider that checks the length would fail the exchange later.
	if len(verifier) < minVerifierLen || len(verifier) > maxVerifierLen ||
		strings.ContainsFunc(verifier, reservedRune) {
		//: the value is not quoted.
		return parameterInvalid("verifier", "it must be 43 to 128 unreserved characters")
	}
	//: usable.
	return nil
}

// reservedRune reports whether r is outside the unreserved set.
func reservedRune(r rune) bool {
	//: a verifier is checked twice per sign-in; a scan is enough.
	return !strings.ContainsRune(unreserved, r)
}
