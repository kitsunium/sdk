package oidc_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kitsunium/sdk/internal/core/security/oidc"
	"github.com/kitsunium/sdk/internal/core/security/secret"
)

// TestClientAuthNamesAreTheRegisteredOnes pins the wire names of OpenID Connect
// Core §9, and that a value nobody declared is not usable.
func TestClientAuthNamesAreTheRegisteredOnes(t *testing.T) {
	t.Parallel()
	for auth, want := range map[oidc.ClientAuth]string{
		oidc.ClientAuthAuto:  "auto",
		oidc.ClientAuthBasic: "client_secret_basic",
		oidc.ClientAuthPost:  "client_secret_post",
		oidc.ClientAuth(9):   "unknown",
	} {
		if auth.String() != want {
			t.Errorf("String() = %q, want %q", auth, want)
		}
		if auth.Known() != (want != "unknown") {
			t.Errorf("Known(%s) = %t", want, auth.Known())
		}
	}
}

// TestTokensNeverPrint pins that no formatting verb shows a token.
func TestTokensNeverPrint(t *testing.T) {
	t.Parallel()
	tokens := oidc.TokensValue{
		Access:  secret.FromString("planted-access"),
		Refresh: secret.FromString("planted-refresh"),
		IDToken: secret.FromString("planted-id"),
	}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
		if out := fmt.Sprintf(verb, tokens); strings.Contains(out, "planted") ||
			strings.Contains(out, fmt.Sprintf("%x", "planted")) {
			t.Errorf("%s shows a token: %s", verb, out)
		}
	}
}
