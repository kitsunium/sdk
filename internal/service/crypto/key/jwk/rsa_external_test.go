package jwk_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"testing"

	corejwk "github.com/kitsunium/sdk/internal/core/crypto/key/jwk"
	"github.com/kitsunium/sdk/internal/kernel/errs"
	"github.com/kitsunium/sdk/internal/service/crypto/key/jwk"
)

// octets returns n octets describing an odd integer of exactly 8*n bits.
func octets(n int) []byte {
	raw := make([]byte, n)
	raw[0], raw[n-1] = 0x80, 0x01
	return raw
}

// rsaDoc renders an RSA JWK from raw modulus and exponent octets.
func rsaDoc(modulus, exponent []byte, extra string) string {
	enc := base64.RawURLEncoding
	return fmt.Sprintf(`{"kty":"RSA","kid":"r1","use":"sig","alg":"RS256","n":%q,"e":%q%s}`,
		enc.EncodeToString(modulus), enc.EncodeToString(exponent), extra)
}

// TestParseRSAPublic pins that the parsed key is the published one, through
// every path that reads it back.
func TestParseRSAPublic(t *testing.T) {
	t.Parallel()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	document := rsaDoc(priv.N.Bytes(), big.NewInt(int64(priv.E)).Bytes(), "")
	key, err := jwk.Parse([]byte(document))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	public, err := key.RSAPublic()
	if err != nil {
		t.Fatalf("RSAPublic: %v", err)
	}
	if !public.Equal(&priv.PublicKey) {
		t.Error("RSAPublic is not the key that was published")
	}
	if key.IsPrivate() || key.Kty() != jwk.TypeRSA || key.Crv() != "" {
		t.Errorf("key = %v, want a public RSA key with no curve", key)
	}
	out, err := key.MarshalPublic()
	if err != nil {
		t.Fatalf("MarshalPublic: %v", err)
	}
	again, err := jwk.Parse(out)
	if err != nil || !again.Equal(key) {
		t.Errorf("round trip = (%v, %v), want the same key", again, err)
	}
	if _, err := key.MarshalPrivate(); !errs.HasCode(err, corejwk.CodeJWKNoPrivateMaterial) {
		t.Errorf("MarshalPrivate err = %v, want NoPrivateMaterial", err)
	}
}

// TestRSAThumbprintIsTheRFC7638Example checks the canonical form against the
// worked example of RFC 7638 §3.1 rather than against this implementation.
func TestRSAThumbprintIsTheRFC7638Example(t *testing.T) {
	t.Parallel()
	key, err := jwk.Parse([]byte(rfc7638Key(t)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	thumb, err := key.Thumbprint()
	if err != nil {
		t.Fatalf("Thumbprint: %v", err)
	}
	if want := rfc7638Thumbprint(); thumb != want {
		t.Errorf("Thumbprint = %q, want %q", thumb, want)
	}
}

// TestParseRefusesAnUnusableRSAKey holds the bounds: every row is a key that
// would verify too much, cost too much, or have two spellings.
func TestParseRefusesAnUnusableRSAKey(t *testing.T) {
	t.Parallel()
	usual := []byte{1, 0, 1}
	even := octets(256)
	even[255] = 0x02
	cases := map[string]struct {
		document string
		want     errs.Code
	}{
		"a modulus of 2047 bits": {
			rsaDoc(append([]byte{0x40}, octets(256)[1:]...), usual, ""), corejwk.CodeJWKOutOfBounds,
		},
		"a modulus of 1024 bits": {rsaDoc(octets(128), usual, ""), corejwk.CodeJWKOutOfBounds},
		"a modulus past 8192 bits": {
			rsaDoc(append([]byte{0x01}, octets(1024)...), usual, ""), corejwk.CodeJWKOutOfBounds,
		},
		"an even modulus":    {rsaDoc(even, usual, ""), corejwk.CodeJWKOutOfBounds},
		"an exponent of one": {rsaDoc(octets(256), []byte{1}, ""), corejwk.CodeJWKOutOfBounds},
		"an even exponent":   {rsaDoc(octets(256), []byte{4}, ""), corejwk.CodeJWKOutOfBounds},
		"an exponent of 2^31+1": {
			rsaDoc(octets(256), []byte{0x80, 0, 0, 1}, ""), corejwk.CodeJWKOutOfBounds,
		},
		"an exponent past 64 bits": {
			rsaDoc(octets(256), octets(9), ""), corejwk.CodeJWKOutOfBounds,
		},
		"a leading zero octet in n": {
			rsaDoc(append([]byte{0}, octets(256)...), usual, ""), corejwk.CodeJWKInvalidEncoding,
		},
		"a leading zero octet in e": {
			rsaDoc(octets(256), []byte{0, 1, 0, 1}, ""), corejwk.CodeJWKInvalidEncoding,
		},
		"no modulus":  {`{"kty":"RSA","e":"AQAB"}`, corejwk.CodeJWKMissingMember},
		"no exponent": {strings.Replace(rsaDoc(octets(256), usual, ""), `"e":`, `"f":`, 1), corejwk.CodeJWKMissingMember},
		"a curve":     {rsaDoc(octets(256), usual, `,"crv":"P-256"`), corejwk.CodeJWKUnsupportedCurve},
		"a private exponent": {
			rsaDoc(octets(256), usual, `,"d":"AQAB"`), corejwk.CodeJWKUnsupportedKeyType,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			key, err := jwk.Parse([]byte(tc.document))
			if !errs.HasCode(err, tc.want) {
				t.Errorf("Parse err = %v, want code %v", err, tc.want)
			}
			if !key.IsZero() {
				t.Errorf("a refused key came back as %v", key)
			}
		})
	}
}

// TestParseAcceptsTheRSABounds pins both ends of the accepted range, so a
// bound that drifted inward is seen too.
func TestParseAcceptsTheRSABounds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		modulus  int
		exponent []byte
	}{
		{"2048 bits and e=3", 256, []byte{3}},
		{"8192 bits and the largest e", 1024, []byte{0x7f, 0xff, 0xff, 0xff}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := jwk.Parse([]byte(rsaDoc(octets(tc.modulus), tc.exponent, ""))); err != nil {
				t.Errorf("Parse: %v", err)
			}
		})
	}
}

// TestParseSetOfRSAKeys pins what an identity provider publishes: a set whose
// every member is RSA.
func TestParseSetOfRSAKeys(t *testing.T) {
	t.Parallel()
	member := rsaDoc(octets(256), []byte{1, 0, 1}, "")
	set, err := jwk.ParseSet([]byte(`{"keys":[` + member + "," + strings.Replace(member, "r1", "r2", 1) + `]}`))
	if err != nil {
		t.Fatalf("ParseSet: %v", err)
	}
	if set.Len() != 2 {
		t.Errorf("Len = %d, want 2", set.Len())
	}
	if _, err := set.ByKid("r2"); err != nil {
		t.Errorf("ByKid: %v", err)
	}
}

// TestRSAPublicRefusesAnotherFamily pins the accessor's own refusal.
func TestRSAPublicRefusesAnotherFamily(t *testing.T) {
	t.Parallel()
	key, err := jwk.Parse([]byte(okpPublicDoc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if _, err := key.RSAPublic(); !errs.HasCode(err, corejwk.CodeJWKTypeMismatch) {
		t.Errorf("RSAPublic err = %v, want TypeMismatch", err)
	}
}

// rfc7638Key is the key of RFC 7638 §3.1.
func rfc7638Key(t *testing.T) string {
	t.Helper()
	modulus := strings.Join([]string{
		"0vx7agoebGcQSuuPiLJXZptN9nndrQmbXEps2aiAFbWhM78LhWx4cbbfAAt",
		"VT86zwu1RK7aPFFxuhDR1L6tSoc_BJECPebWKRXjBZCiFV4n3oknjhMstn6",
		"4tZ_2W-5JsGY4Hc5n9yBXArwl93lqt7_RN5w6Cf0h4QyQ5v-65YGjQR0_FD",
		"W2QvzqY368QQMicAtaSqzs8KJZgnYb9c7d0zgdAZHzu6qMQvRL5hajrn1n9",
		"1CbOpbISD08qNLyrdkt-bFTWhAI4vMQFh6WeZu0fM4lFd2NcRwr3XPksINH",
		"aQ-G_xBniIqbw0Ls1jF44-csFCur-kEgU8awapJzKnqDKgw",
	}, "")
	raw, err := json.Marshal(map[string]string{
		"kty": "RSA", "n": modulus, "e": "AQAB", "alg": "RS256", "kid": "2011-04-29",
	})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	return string(raw)
}

// rfc7638Thumbprint is the digest RFC 7638 §3.1 prints for that key.
func rfc7638Thumbprint() string {
	return strings.Join([]string{"NzbLsXh8uDCcd-6MNwXF4W_7noW", "XFZAfHkxZsRGC9Xs"}, "")
}
