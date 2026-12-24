package token_test

import (
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"math/big"
	"testing"

	"github.com/kitsunium/sdk/pkg/v1/errs"
	"github.com/kitsunium/sdk/pkg/v1/security/token"
)

// rs256Payload expires in 2100: these tests are about keys, not clocks.
const rs256Payload = `{"iss":"https://idp.example","sub":"alice","aud":"api","exp":4102444800}`

// rs256Input renders the signing input of a token declaring alg.
func rs256Input(alg string) string {
	enc := base64.RawURLEncoding
	return enc.EncodeToString([]byte(`{"alg":"`+alg+`","kid":"k1"}`)) + "." +
		enc.EncodeToString([]byte(rs256Payload))
}

// TestAnIdentityProvidersRSAKeysVerifyThroughThePublicAPI walks a relying
// party's path to an issuer that offers RS256 and nothing else, with only
// pkg/v1: its JWK Set is parsed, its tokens verify, and nobody else's do.
func TestAnIdentityProvidersRSAKeysVerifyThroughThePublicAPI(t *testing.T) {
	t.Parallel()
	enc := base64.RawURLEncoding
	published, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	stranger, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	set, err := token.ParseJWKSet(fmt.Appendf(nil,
		`{"keys":[{"kty":"RSA","kid":"k1","use":"sig","alg":"RS256","n":%q,"e":%q}]}`,
		enc.EncodeToString(published.N.Bytes()), enc.EncodeToString(big.NewInt(int64(published.E)).Bytes())))
	if err != nil {
		t.Fatalf("ParseJWKSet: %v", err)
	}
	cfg := token.VerifierConfig{Issuer: "https://idp.example", Audience: "api"}
	single, err := token.NewRS256Verifier(&published.PublicKey, cfg)
	if err != nil {
		t.Fatalf("NewRS256Verifier: %v", err)
	}
	many, err := token.NewSetVerifier(set, cfg)
	if err != nil {
		t.Fatalf("NewSetVerifier: %v", err)
	}
	sign := func(key *rsa.PrivateKey) string {
		input := rs256Input("RS256")
		digest := sha256.Sum256([]byte(input))
		signature, serr := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
		if serr != nil {
			t.Fatalf("SignPKCS1v15: %v", serr)
		}
		return input + "." + enc.EncodeToString(signature)
	}
	//: algorithm confusion: the published key used as an HMAC secret.
	mac := hmac.New(sha256.New, x509.MarshalPKCS1PublicKey(&published.PublicKey))
	mac.Write([]byte(rs256Input("HS256")))
	confused := rs256Input("HS256") + "." + enc.EncodeToString(mac.Sum(nil))

	for name, verifier := range map[string]token.Verifier{"NewRS256Verifier": single, "NewSetVerifier": many} {
		claims, err := verifier.Verify(sign(published))
		if err != nil || claims.Subject() != "alice" {
			t.Errorf("%s: the issuer's token = (%v, %v)", name, claims, err)
		}
		for attack, tc := range map[string]struct {
			token string
			code  errs.Code
		}{
			"another key":                  {sign(stranger), token.CodeSignatureInvalid},
			"HS256 keyed by the RSA key":   {confused, token.CodeAlgorithmMismatch},
			"the unsecured none algorithm": {rs256Input("none") + ".", token.CodeAlgorithmNone},
		} {
			if _, err := verifier.Verify(tc.token); !errs.HasCode(err, tc.code) {
				t.Errorf("%s, %s: err = %v, want %v", name, attack, err, tc.code)
			}
		}
	}
}
