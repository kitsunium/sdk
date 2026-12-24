package token_test

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/kitsunium/sdk/internal/core/security/secret"
	coretoken "github.com/kitsunium/sdk/internal/core/security/token"
	"github.com/kitsunium/sdk/internal/kernel/clock"
	"github.com/kitsunium/sdk/internal/kernel/errs"
	svctoken "github.com/kitsunium/sdk/internal/service/security/token"
)

// pemOf renders one PEM block.
func pemOf(label string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: label, Bytes: der}))
}

// pkcs1Of is key as GitHub hands it out.
func pkcs1Of(key *rsa.PrivateKey) string {
	return pemOf("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(key))
}

// pkcs8Of is a private key in PKCS #8.
func pkcs8Of(t *testing.T, key any) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
	}
	return pemOf("PRIVATE KEY", der)
}

// TestRS256IssuerSignsWhatCryptoRSAVerifies is the acceptance row, judged by the
// standard library alone: the header names RS256, and the signature is the
// key's, from either form of the key.
func TestRS256IssuerSignsWhatCryptoRSAVerifies(t *testing.T) {
	t.Parallel()
	key := rsaKeys()[0]
	for name, text := range map[string]string{
		"PKCS #1":                  pkcs1Of(key),
		"PKCS #8":                  pkcs8Of(t, key),
		"a file with blank ends":   "\n" + pkcs1Of(key) + "\n\n",
		"a file with CRLF endings": strings.ReplaceAll(pkcs1Of(key), "\n", "\r\n"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			issuer, err := svctoken.NewRS256Issuer(secret.FromString(text), svctoken.IssuerConfig{
				Issuer: "app-1", Lifetime: 9 * time.Minute, Clock: clock.NewManualClock(epoch),
			})
			if err != nil {
				t.Fatalf("NewRS256Issuer: %v", err)
			}
			signed, err := issuer.Issue(coretoken.ClaimsValue{})
			if err != nil {
				t.Fatalf("Issue: %v", err)
			}
			parts := strings.Split(signed, ".")
			if len(parts) != 3 {
				t.Fatalf("the token has %d segments", len(parts))
			}
			header, err := base64.RawURLEncoding.DecodeString(parts[0])
			if err != nil || string(header) != `{"alg":"RS256","typ":"JWT"}` {
				t.Errorf("header = %s (%v)", header, err)
			}
			payload, err := base64.RawURLEncoding.DecodeString(parts[1])
			if want := fmt.Sprintf(`"exp":%d`, epoch.Add(9*time.Minute).Unix()); err != nil || !strings.Contains(string(payload), want) {
				t.Errorf("payload = %s (%v), want %s", payload, err, want)
			}
			signature, err := base64.RawURLEncoding.DecodeString(parts[2])
			if err != nil {
				t.Fatalf("DecodeString: %v", err)
			}
			digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
			if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digest[:], signature); err != nil {
				t.Errorf("crypto/rsa refuses the signature: %v", err)
			}
			if err := rsa.VerifyPKCS1v15(&rsaKeys()[1].PublicKey, crypto.SHA256, digest[:], signature); err == nil {
				t.Error("another key verifies the signature")
			}
			verifier, err := svctoken.NewRS256Verifier(&key.PublicKey, svctoken.VerifierConfig{
				Issuer: "app-1", Clock: clock.NewManualClock(epoch),
			})
			if err != nil {
				t.Fatalf("NewRS256Verifier: %v", err)
			}
			if _, err := verifier.Verify(signed); err != nil {
				t.Errorf("the SDK's own verifier: %v", err)
			}
		})
	}
}

// smallPrimes is a PKCS #1 key whose modulus and exponents are key's and whose
// three primes are not its factors.
func smallPrimes(t *testing.T, key *rsa.PrivateKey) string {
	t.Helper()
	type prime struct{ Prime, Exp, Coeff *big.Int }
	one := big.NewInt(1)
	der, err := asn1.Marshal(struct {
		Version              int
		N                    *big.Int
		E                    int
		D, P, Q, Dp, Dq, Inv *big.Int
		More                 []prime
	}{1, key.N, key.E, key.D, big.NewInt(5), big.NewInt(7), one, one, one, []prime{{big.NewInt(11), one, one}}})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	return pemOf("RSA PRIVATE KEY", der)
}

// TestRS256IssuerRefusesAnUnsuitableKey covers every text that is not one
// unencrypted RSA private key within the bounds, and that no refusal quotes it.
func TestRS256IssuerRefusesAnUnsuitableKey(t *testing.T) {
	t.Parallel()
	key := rsaKeys()[0]
	//: below the floor of RFC 7518 §3.3.
	small, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	curve, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	pkix, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey: %v", err)
	}
	der := x509.MarshalPKCS1PrivateKey(key)
	many, err := rsa.GenerateMultiPrimeKey(rand.Reader, 3, 2048)
	if err != nil {
		t.Fatalf("GenerateMultiPrimeKey: %v", err)
	}
	other := pkcs1Of(rsaKeys()[1])
	damaged := append([]byte(nil), der...)
	damaged[len(damaged)/2] ^= 1
	for name, text := range map[string]string{
		"nothing":                       "",
		"a path":                        "/etc/planted/app.pem",
		"the DER with no label":         string(der),
		"1024 bits":                     pkcs1Of(small),
		"a P-256 key":                   pkcs8Of(t, curve),
		"the public half":               pemOf("PUBLIC KEY", pkix),
		"a label for another structure": pemOf("PRIVATE KEY", der),
		"an encrypted PKCS #8 label":    pemOf("ENCRYPTED PRIVATE KEY", der),
		"an encrypted PKCS #1 key": string(pem.EncodeToMemory(&pem.Block{
			Type: "RSA PRIVATE KEY", Bytes: der,
			Headers: map[string]string{"Proc-Type": "4,ENCRYPTED", "DEK-Info": "AES-256-CBC,00"},
		})),
		"a damaged key":                       pemOf("RSA PRIVATE KEY", damaged),
		"a truncated key":                     pemOf("RSA PRIVATE KEY", der[:len(der)-9]),
		"two keys":                            pkcs1Of(key) + pkcs1Of(rsaKeys()[1]),
		"trailing text":                       pkcs1Of(key) + "planted",
		"leading text":                        "planted\n" + pkcs1Of(key),
		"a truncated key, then another":       other[:len(other)/2] + "\n" + pkcs1Of(key),
		"a damaged key, then another":         strings.Replace(other, "MII", "M!I", 1) + pkcs1Of(key),
		"a damaged label, then a key":         strings.Replace(other, "-----BEGIN ", "----BEGIN ", 1) + pkcs1Of(key),
		"three primes":                        pkcs1Of(many),
		"three primes in PKCS #8":             pkcs8Of(t, many),
		"small primes and a 2048-bit modulus": smallPrimes(t, key),
	} {
		issuer, err := svctoken.NewRS256Issuer(secret.FromString(text), svctoken.IssuerConfig{Lifetime: time.Minute})
		if !errs.HasCode(err, coretoken.CodeKeyUnsuitable) || issuer != nil {
			t.Errorf("%s: NewRS256Issuer = (%v, %v), want KeyUnsuitable", name, issuer, err)
		}
		if shown := fmt.Sprintf("%+v %#v %v", err, err, errs.FieldsOf(err)); strings.Contains(shown, "planted") ||
			strings.Contains(shown, base64.StdEncoding.EncodeToString(der[:24])) {
			t.Errorf("%s: the refusal quotes the key: %s", name, shown)
		}
		for cause := errors.Unwrap(err); cause != nil; cause = errors.Unwrap(cause) {
			if !errs.HasCode(cause, coretoken.CodeKeyUnsuitable) {
				t.Errorf("%s: a foreign cause is reachable: %v", name, cause)
			}
		}
	}
}

// TestRS256IssuerDoesNotPrintItsKey dumps an issuer the way a careless log line
// would: no private number of the key is in it.
func TestRS256IssuerDoesNotPrintItsKey(t *testing.T) {
	t.Parallel()
	key := rsaKeys()[0]
	issuer, err := svctoken.NewRS256Issuer(secret.FromString(pkcs1Of(key)), svctoken.IssuerConfig{Lifetime: time.Minute})
	if err != nil {
		t.Fatalf("NewRS256Issuer: %v", err)
	}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x"} {
		shown := fmt.Sprintf(verb, issuer)
		for name, number := range map[string]string{
			"exponent": key.D.String(), "exponent in hex": key.D.Text(16),
			"prime": key.Primes[0].String(), "prime in hex": key.Primes[0].Text(16),
		} {
			if strings.Contains(shown, number) {
				t.Errorf("%s shows the private %s", verb, name)
			}
		}
	}
}
