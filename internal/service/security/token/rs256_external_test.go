package token_test

import (
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"

	corejwk "github.com/kitsunium/sdk/internal/core/crypto/key/jwk"
	coretoken "github.com/kitsunium/sdk/internal/core/security/token"
	"github.com/kitsunium/sdk/internal/kernel/clock"
	"github.com/kitsunium/sdk/internal/kernel/errs"
	"github.com/kitsunium/sdk/internal/service/crypto/key/jwk"
	svctoken "github.com/kitsunium/sdk/internal/service/security/token"
)

// rsaKeys are the two test keys, generated once: an RSA key costs far more to
// make than to use.
var rsaKeys = sync.OnceValue(func() [2]*rsa.PrivateKey {
	var keys [2]*rsa.PrivateKey
	for i := range keys {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		keys[i] = key
	}
	return keys
})

// segment renders one JWS segment.
func segment(raw []byte) string { return base64.RawURLEncoding.EncodeToString(raw) }

// signRS256 mints a compact RS256 token with crypto/rsa, so that the verifier
// is judged by another implementation than this package's issuer.
func signRS256(t *testing.T, key *rsa.PrivateKey, header, payload string) string {
	t.Helper()
	input := segment([]byte(header)) + "." + segment([]byte(payload))
	digest := sha256.Sum256([]byte(input))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("SignPKCS1v15: %v", err)
	}
	return input + "." + segment(signature)
}

// rsaPayload is a claim set live at epoch.
func rsaPayload() string {
	return fmt.Sprintf(`{"iss":"https://issuer.example","sub":"alice","aud":"api","exp":%d}`, epoch.Add(time.Hour).Unix())
}

// rsaMember renders key's public half as a JWK Set member.
func rsaMember(key *rsa.PrivateKey, kid, alg string) string {
	return fmt.Sprintf(`{"kty":"RSA","kid":%q,"use":"sig","alg":%q,"n":%q,"e":%q}`, kid, alg,
		segment(key.N.Bytes()), segment(big.NewInt(int64(key.E)).Bytes()))
}

// TestRS256VerifiesTheBoundKeyOnly is the acceptance row: the key's own token
// verifies, another key's does not, and neither does a tampered one.
func TestRS256VerifiesTheBoundKeyOnly(t *testing.T) {
	t.Parallel()
	keys := rsaKeys()
	verifier, err := svctoken.NewRS256Verifier(&keys[0].PublicKey, svctoken.VerifierConfig{
		Issuer: "https://issuer.example", Audience: "api", Clock: clock.NewManualClock(epoch),
	})
	if err != nil {
		t.Fatalf("NewRS256Verifier: %v", err)
	}
	const header = `{"alg":"RS256","typ":"JWT"}`
	good := signRS256(t, keys[0], header, rsaPayload())
	claims, err := verifier.Verify(good)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if claims.Subject() != "alice" {
		t.Errorf("Subject = %q, want alice", claims.Subject())
	}
	parts := strings.Split(good, ".")
	forged := segment([]byte(strings.Replace(rsaPayload(), "alice", "mallory", 1)))
	raw, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("DecodeString: %v", err)
	}
	for name, token := range map[string]string{
		"another key":           signRS256(t, keys[1], header, rsaPayload()),
		"a tampered payload":    parts[0] + "." + forged + "." + parts[2],
		"a signature one short": parts[0] + "." + parts[1] + "." + segment(raw[1:]),
		"a padded signature":    parts[0] + "." + parts[1] + "." + segment(append([]byte{0}, raw...)),
		"no signature":          parts[0] + "." + parts[1] + ".",
	} {
		claims, err := verifier.Verify(token)
		if !errs.HasCode(err, coretoken.CodeSignatureInvalid) {
			t.Errorf("%s: err = %v, want SignatureInvalid", name, err)
		}
		if claims.Subject() != "" {
			t.Errorf("%s: a refused token returned claims", name)
		}
	}
}

// TestRS256RefusesEveryOtherAlgorithm is algorithm confusion, played with
// every form of the RSA public key an attacker can use as an HMAC secret, and
// the unsecured token beside it.
func TestRS256RefusesEveryOtherAlgorithm(t *testing.T) {
	t.Parallel()
	key := rsaKeys()[0]
	pkix, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey: %v", err)
	}
	set, err := jwk.ParseSet([]byte(`{"keys":[` + rsaMember(key, "r1", "RS256") + `]}`))
	if err != nil {
		t.Fatalf("ParseSet: %v", err)
	}
	cfg := svctoken.VerifierConfig{Clock: clock.NewManualClock(epoch)}
	single, err := svctoken.NewRS256Verifier(&key.PublicKey, cfg)
	if err != nil {
		t.Fatalf("NewRS256Verifier: %v", err)
	}
	many, err := svctoken.NewSetVerifier(set, cfg)
	if err != nil {
		t.Fatalf("NewSetVerifier: %v", err)
	}
	verifiers := map[string]coretoken.Verifier{"single key": single, "key set": many}
	secrets := map[string][]byte{
		"PKIX DER":  pkix,
		"PKIX PEM":  pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pkix}),
		"PKCS1 DER": x509.MarshalPKCS1PublicKey(&key.PublicKey),
		"modulus":   key.N.Bytes(),
	}
	hs256 := segment([]byte(`{"alg":"HS256","kid":"r1"}`)) + "." + segment([]byte(rsaPayload()))
	none := segment([]byte(`{"alg":"none","kid":"r1"}`)) + "." + segment([]byte(rsaPayload())) + "."
	for verifierName, verifier := range verifiers {
		for secretName, secret := range secrets {
			mac := hmac.New(sha256.New, secret)
			mac.Write([]byte(hs256))
			_, err := verifier.Verify(hs256 + "." + segment(mac.Sum(nil)))
			if !errs.HasCode(err, coretoken.CodeAlgorithmMismatch) {
				t.Errorf("%s, HS256 keyed with the %s: err = %v, want AlgorithmMismatch", verifierName, secretName, err)
			}
		}
		if _, err := verifier.Verify(none); !errs.HasCode(err, coretoken.CodeAlgorithmNone) {
			t.Errorf("%s, alg none: err = %v, want AlgorithmNone", verifierName, err)
		}
		for _, alg := range []string{"RS384", "RS512", "PS256", "ES256", "rs256"} {
			token := signRS256(t, key, `{"alg":"`+alg+`","kid":"r1"}`, rsaPayload())
			if _, err := verifier.Verify(token); !errs.HasCode(err, coretoken.CodeAlgorithmMismatch) {
				t.Errorf("%s, alg %s: err = %v, want AlgorithmMismatch", verifierName, alg, err)
			}
		}
	}
}

// TestRS256RefusesAnUnsuitableKey holds the constructor to the bounds a
// published key is parsed under.
func TestRS256RefusesAnUnsuitableKey(t *testing.T) {
	t.Parallel()
	good := rsaKeys()[0].PublicKey
	short := new(big.Int).SetBit(big.NewInt(1), 2046, 1)
	for name, key := range map[string]*rsa.PublicKey{
		"nil":                    nil,
		"no modulus":             {E: 65537},
		"a negative modulus":     {N: new(big.Int).Neg(good.N), E: good.E},
		"a modulus of 2047 bits": {N: short, E: good.E},
		"an even modulus":        {N: new(big.Int).Lsh(good.N, 1), E: good.E},
		"an exponent of one":     {N: good.N, E: 1},
		"a negative exponent":    {N: good.N, E: -65537},
		"an even exponent":       {N: good.N, E: 65536},
	} {
		if _, err := svctoken.NewRS256Verifier(key, svctoken.VerifierConfig{}); !errs.HasCode(err, coretoken.CodeKeyUnsuitable) {
			t.Errorf("%s: err = %v, want KeyUnsuitable", name, err)
		}
	}
}

// TestRS256KeepsItsOwnKey pins the copy: *rsa.PublicKey is mutable, and a
// verifier must not follow a caller who reuses it.
func TestRS256KeepsItsOwnKey(t *testing.T) {
	t.Parallel()
	keys := rsaKeys()
	handed := rsa.PublicKey{N: new(big.Int).Set(keys[0].N), E: keys[0].E}
	verifier, err := svctoken.NewRS256Verifier(&handed, svctoken.VerifierConfig{Clock: clock.NewManualClock(epoch)})
	if err != nil {
		t.Fatalf("NewRS256Verifier: %v", err)
	}
	handed.N.Set(keys[1].N)
	if _, err := verifier.Verify(signRS256(t, keys[0], `{"alg":"RS256"}`, rsaPayload())); err != nil {
		t.Errorf("the verifier followed the caller's key: %v", err)
	}
}

// TestSetVerifierSelectsAnRSAKeyByKid is an identity provider's shape: two RSA
// keys in one set, the token naming one of them.
func TestSetVerifierSelectsAnRSAKeyByKid(t *testing.T) {
	t.Parallel()
	keys := rsaKeys()
	set, err := jwk.ParseSet([]byte(`{"keys":[` + rsaMember(keys[0], "r1", "RS256") + "," + rsaMember(keys[1], "r2", "RS256") + `]}`))
	if err != nil {
		t.Fatalf("ParseSet: %v", err)
	}
	verifier, err := svctoken.NewSetVerifier(set, svctoken.VerifierConfig{Clock: clock.NewManualClock(epoch)})
	if err != nil {
		t.Fatalf("NewSetVerifier: %v", err)
	}
	if _, err := verifier.Verify(signRS256(t, keys[1], `{"alg":"RS256","kid":"r2"}`, rsaPayload())); err != nil {
		t.Errorf("the named key's token: %v", err)
	}
	if _, err := verifier.Verify(signRS256(t, keys[1], `{"alg":"RS256","kid":"r1"}`, rsaPayload())); !errs.HasCode(err, coretoken.CodeSignatureInvalid) {
		t.Errorf("a token naming the other key: err = %v, want SignatureInvalid", err)
	}
}

// TestAnRSAKeyPublishedForAnotherAlgorithmIsRefused pins that the publisher's
// "alg" is honoured, not ignored.
func TestAnRSAKeyPublishedForAnotherAlgorithmIsRefused(t *testing.T) {
	t.Parallel()
	key, err := jwk.Parse([]byte(rsaMember(rsaKeys()[0], "r1", "PS256")))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if _, err := svctoken.NewVerifierFromJWK(key, svctoken.VerifierConfig{}); !errs.HasCode(err, coretoken.CodeKeyUnsuitable) {
		t.Errorf("err = %v, want KeyUnsuitable", err)
	}
	if _, err := jwk.Parse([]byte(`{"kty":"RSA","n":"AQAB","e":"AQAB"}`)); !errs.HasCode(err, corejwk.CodeJWKOutOfBounds) {
		t.Errorf("a toy RSA key: err = %v, want OutOfBounds", err)
	}
}
