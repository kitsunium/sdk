package jwk

import (
	"crypto/rsa"
	"math/big"

	corejwk "github.com/kitsunium/sdk/internal/core/crypto/key/jwk"
	"github.com/kitsunium/sdk/internal/kernel/errs"
	"github.com/kitsunium/sdk/internal/service/data/codec/jcs"
)

const (
	// MinRSAModulusBits is the smallest RSA modulus Parse accepts. RFC 7518
	// §3.3 requires 2048 bits or more for RS256.
	MinRSAModulusBits int = 2048
	// MaxRSAModulusBits is the largest. A verification costs arithmetic over
	// the whole modulus, and its size is chosen by whoever published the
	// document, so it is bounded before any key is built from it.
	MaxRSAModulusBits int = 8192
	// minRSAExponent is the smallest public exponent RSA allows.
	minRSAExponent int64 = 3
	// maxRSAExponent is the largest exponent an int holds on every platform:
	// crypto/rsa keeps it in an int, which is 32 bits wide on some.
	maxRSAExponent int64 = 1<<31 - 1
)

// parseRSA validates an "RSA" JWK (RFC 7518 §6.3.1).
func parseRSA(base KeyValue, raw keyJSON) (key KeyValue, err error) {
	//: a curve on an RSA key is a contradiction, not a stray member.
	if base.crv != "" {
		//: reject rather than silently drop.
		return KeyValue{}, corejwk.UnsupportedCurve
	}
	//: a private RSA key has no use here, and dropping its "d" would hand
	//: back a key that looks like the one the caller loaded.
	if raw.D != "" {
		//: name the reason, never the member's value.
		return KeyValue{}, errs.Wrap(corejwk.UnsupportedKeyType, errs.WrapParams{},
			errs.String("why", "an RSA key is accepted in its public form only"))
	}
	//: both members are required.
	if raw.N == "" || raw.E == "" {
		//: an RSA JWK without n/e describes nothing.
		return KeyValue{}, corejwk.MissingMember
	}
	modulus, nerr := b64DecodeUint(raw.N)
	//: already typed as InvalidEncoding.
	if nerr != nil {
		//: propagate the encoding refusal untouched.
		return KeyValue{}, nerr
	}
	exponent, eerr := b64DecodeUint(raw.E)
	//: already typed as InvalidEncoding.
	if eerr != nil {
		//: propagate the encoding refusal untouched.
		return KeyValue{}, eerr
	}
	//: the check a decoder that only reads integers skips.
	if berr := checkRSABounds(modulus, exponent); berr != nil {
		//: outside what a signing key is made of.
		return KeyValue{}, berr
	}
	base.x, base.y = modulus, exponent
	//: a public RSA key.
	return base, nil
}

// b64DecodeUint parses a Base64urlUInt member (RFC 7518 §2): the minimal
// big-endian octets, so a leading zero octet is refused. Accepting one would
// give a single key two spellings, and two thumbprints.
func b64DecodeUint(member string) (raw []byte, err error) {
	decoded, derr := b64Decode(member)
	//: propagate the already-typed encoding failure untouched.
	if derr != nil {
		//: origin wins; nothing to add here.
		return nil, derr
	}
	//: zero is "AA", and no member of an RSA key is zero.
	if len(decoded) == 0 || decoded[0] == 0 {
		//: not the minimal form.
		return nil, errs.Wrap(corejwk.InvalidEncoding, errs.WrapParams{},
			errs.String("why", "the integer has a leading zero octet"))
	}
	//: the minimal octets.
	return decoded, nil
}

// checkRSABounds refuses a modulus or an exponent no signing key has.
func checkRSABounds(modulus, exponent []byte) error {
	bits := new(big.Int).SetBytes(modulus).BitLen()
	//: too small to resist factoring, or too large to verify cheaply.
	if bits < MinRSAModulusBits || bits > MaxRSAModulusBits {
		//: the size is a public fact about the key.
		return errs.Wrap(corejwk.OutOfBounds, errs.WrapParams{},
			errs.String("member", "n"), errs.Int("bits", bits))
	}
	//: a product of two odd primes is odd.
	if modulus[len(modulus)-1]&1 == 0 {
		//: not an RSA modulus.
		return errs.Wrap(corejwk.OutOfBounds, errs.WrapParams{},
			errs.String("member", "n"), errs.String("why", "the modulus is even"))
	}
	value := new(big.Int).SetBytes(exponent)
	//: an exponent an int cannot hold would be truncated into another key's,
	//: and an even one shares a factor with every totient.
	if !value.IsInt64() || value.Int64() < minRSAExponent ||
		value.Int64() > maxRSAExponent || value.Bit(0) == 0 {
		//: not an RSA public exponent.
		return errs.Wrap(corejwk.OutOfBounds, errs.WrapParams{},
			errs.String("member", "e"))
	}
	//: a plausible signing key.
	return nil
}

// FromRSAPublic builds an RSA JWK from a public key, under the same bounds
// Parse applies to a published one. The key is copied.
func FromRSAPublic(pub *rsa.PublicKey) (key KeyValue, err error) {
	//: a nil or empty key holds nothing, and a negative number is not one
	//: whose octets mean anything.
	if pub == nil || pub.N == nil || pub.N.Sign() <= 0 || pub.E <= 0 {
		//: nothing to represent.
		return KeyValue{}, corejwk.MissingMember
	}
	modulus, exponent := pub.N.Bytes(), big.NewInt(int64(pub.E)).Bytes()
	//: the one place the bounds are stated.
	if berr := checkRSABounds(modulus, exponent); berr != nil {
		//: outside what a signing key is made of.
		return KeyValue{}, berr
	}
	//: Bytes allocates, so nothing here is the caller's.
	return KeyValue{kty: TypeRSA, x: modulus, y: exponent}, nil
}

// RSAPublic returns the key as a *rsa.PublicKey, a fresh one on every call.
func (k KeyValue) RSAPublic() (pub *rsa.PublicKey, err error) {
	//: only an RSA key has an RSA rendering.
	if k.kty != TypeRSA {
		//: wrong family for this accessor.
		return nil, corejwk.TypeMismatch
	}
	//: the exponent was bounded to 31 bits by Parse, so the conversion is exact.
	return &rsa.PublicKey{
		N: new(big.Int).SetBytes(k.x),
		E: int(new(big.Int).SetBytes(k.y).Int64()),
	}, nil
}

// rsaWire moves an RSA key's two octet members to the names RFC 7518 gives
// them.
func (k KeyValue) rsaWire(raw keyJSON) (wire keyJSON, err error) {
	//: an RSA key is its modulus and its exponent, both or neither.
	if len(k.y) == 0 {
		//: nothing to publish.
		return keyJSON{}, corejwk.MissingMember
	}
	raw.X = ""
	raw.N, raw.E = b64Encode(k.x), b64Encode(k.y)
	//: the publishable member set.
	return raw, nil
}

// thumbprintRSA builds the canonical form of an RSA key: e, kty, n.
func (k KeyValue) thumbprintRSA() (canonical []byte, err error) {
	//: an incomplete key has no thumbprint to be identified by.
	if len(k.x) == 0 || len(k.y) == 0 {
		//: nothing to hash.
		return nil, corejwk.MissingMember
	}
	//: the required members, in RFC 8785's canonical form.
	return jcs.Marshal(map[string]string{"e": b64Encode(k.y), "kty": "RSA", "n": b64Encode(k.x)})
}
