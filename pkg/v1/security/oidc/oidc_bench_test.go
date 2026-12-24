package oidc_test

import (
	"maps"
	"testing"
	"time"

	"github.com/kitsunium/sdk/pkg/v1/security/oidc"
	"github.com/kitsunium/sdk/pkg/v1/security/secret"
	"github.com/kitsunium/sdk/pkg/v1/security/token"
)

// sinks so nothing measured below can be proven unused and elided.
var (
	claimsSink token.Claims
	textSink   string
	errSink    error
)

// benchClient returns a discovered client whose key cache is warm, a nonce, and
// the ID token minted for claims over the usual set.
func benchClient(b *testing.B, overrides map[string]any) (client *oidc.Provider, nonce string, raw secret.Value) {
	b.Helper()
	provider := newGitLab(b)
	client, err := oidc.Discover(b.Context(), oidc.Config{
		Issuer: provider.server.URL, ClientID: "app", ClientSecret: secret.FromString("s3cret"),
		RedirectURL: "https://app.example/callback", Scopes: []string{"openid"},
	})
	if err != nil {
		b.Fatalf("Discover: %v", err)
	}
	nonce = oidc.NewNonce()
	claims := map[string]any{
		"iss": provider.server.URL, "sub": "4242", "aud": "app", "nonce": nonce,
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
		"groups_direct": []string{"platform", "platform/security"},
	}
	good := secret.FromString(mintIDToken(b, claims))
	if _, err := client.VerifyIDToken(b.Context(), good, nonce); err != nil {
		b.Fatalf("VerifyIDToken: %v", err)
	}
	maps.Copy(claims, overrides)
	return client, nonce, secret.FromString(mintIDToken(b, claims))
}

// BenchmarkVerifyIDToken is the row the package is sized on: RS256 over a
// cached 2048-bit key, and every claim check.
func BenchmarkVerifyIDToken(b *testing.B) {
	client, nonce, raw := benchClient(b, nil)
	b.ReportAllocs()
	for b.Loop() {
		claimsSink, errSink = client.VerifyIDToken(b.Context(), raw, nonce)
	}
	if errSink != nil {
		b.Fatal(errSink)
	}
}

// BenchmarkVerifyIDToken_Parallel is the same with every core at the key cache.
func BenchmarkVerifyIDToken_Parallel(b *testing.B) {
	client, nonce, raw := benchClient(b, nil)
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := client.VerifyIDToken(b.Context(), raw, nonce); err != nil {
				b.Errorf("VerifyIDToken: %v", err)
				return
			}
		}
	})
}

// BenchmarkVerifyIDToken_WrongNonce is a refusal after the signature: it must
// not cost more than an acceptance.
func BenchmarkVerifyIDToken_WrongNonce(b *testing.B) {
	client, nonce, raw := benchClient(b, map[string]any{"nonce": oidc.NewNonce()})
	b.ReportAllocs()
	for b.Loop() {
		claimsSink, errSink = client.VerifyIDToken(b.Context(), raw, nonce)
	}
	if errSink == nil {
		b.Fatal("another sign-in's nonce was accepted")
	}
}

// BenchmarkVerifyIDToken_Unsecured is alg "none", refused before any key.
func BenchmarkVerifyIDToken_Unsecured(b *testing.B) {
	client, nonce, _ := benchClient(b, nil)
	raw := secret.FromString(part(b, map[string]string{"alg": "none", "kid": "k1"}) + "." +
		part(b, map[string]string{"sub": "4242"}) + ".")
	b.ReportAllocs()
	for b.Loop() {
		claimsSink, errSink = client.VerifyIDToken(b.Context(), raw, nonce)
	}
	if errSink == nil {
		b.Fatal("an unsecured token was accepted")
	}
}

// BenchmarkAuthCodeURL is the other half of a sign-in that makes no request.
func BenchmarkAuthCodeURL(b *testing.B) {
	client, nonce, _ := benchClient(b, nil)
	state, verifier := oidc.NewState(), oidc.NewCodeVerifier()
	b.ReportAllocs()
	for b.Loop() {
		textSink, errSink = client.AuthCodeURL(state, nonce, verifier)
	}
}
