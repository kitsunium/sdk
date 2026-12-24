package token_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kitsunium/sdk/pkg/v1/clock"
	"github.com/kitsunium/sdk/pkg/v1/security/secret"
	"github.com/kitsunium/sdk/pkg/v1/security/token"
)

// TestAGitHubAppSignsItsOwnToken walks an application's path with only pkg/v1:
// the key file GitHub hands out, the claims GitHub asks for, and a judge that is
// not this SDK.
func TestAGitHubAppSignsItsOwnToken(t *testing.T) {
	t.Parallel()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	file := secret.New(pem.EncodeToMemory(&pem.Block{
		Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key),
	}))
	//: one instant for the iat given and the exp the issuer computes.
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	issuer, err := token.NewRS256Issuer(file, token.IssuerConfig{
		Issuer: "Iv1.app", Lifetime: 9 * time.Minute, Clock: clock.NewManualClock(now),
	})
	if err != nil {
		t.Fatalf("NewRS256Issuer: %v", err)
	}
	signed, err := issuer.Issue(token.NewClaims().WithIssuedAt(now.Add(-time.Minute)))
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	input, last, _ := cutLast(signed)
	signature, err := base64.RawURLEncoding.DecodeString(last)
	if err != nil {
		t.Fatalf("DecodeString: %v", err)
	}
	digest := sha256.Sum256([]byte(input))
	if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digest[:], signature); err != nil {
		t.Errorf("crypto/rsa refuses the signature: %v", err)
	}
	_, payload, _ := strings.Cut(input, ".")
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		t.Fatalf("DecodeString: %v", err)
	}
	var claims struct {
		Issuer   string `json:"iss"`
		IssuedAt int64  `json:"iat"`
		Expiry   int64  `json:"exp"`
	}
	if err := json.Unmarshal(raw, &claims); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	//: GitHub refuses a lifetime over ten minutes: a minute back, nine ahead.
	iat, exp := now.Add(-time.Minute).Unix(), now.Add(9*time.Minute).Unix()
	if claims.Issuer != "Iv1.app" || claims.IssuedAt != iat || claims.Expiry != exp {
		t.Errorf("claims = %+v, want iat %d and exp %d", claims, iat, exp)
	}
}

// cutLast cuts a token before its last segment.
func cutLast(signed string) (input, last string, found bool) {
	at := strings.LastIndexByte(signed, '.')
	if at < 0 {
		return signed, "", false
	}
	return signed[:at], signed[at+1:], true
}

// A key that is not one is refused by name, and the refusal quotes nothing.
func ExampleNewRS256Issuer() {
	_, err := token.NewRS256Issuer(secret.FromString("/run/secrets/app.pem"), token.IssuerConfig{Lifetime: 9 * time.Minute})
	fmt.Println(errors.Is(err, token.KeyUnsuitable))
	// Output: true
}
