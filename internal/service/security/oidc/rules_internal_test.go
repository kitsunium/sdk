package oidc

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"slices"
	"testing"

	coretoken "github.com/kitsunium/sdk/internal/core/security/token"
	"github.com/kitsunium/sdk/internal/service/crypto/key/jwk"
)

// TestIsLoopback pins the one relaxation of TLS, look-alikes included.
func TestIsLoopback(t *testing.T) {
	t.Parallel()
	for host, want := range map[string]bool{
		"127.0.0.1": true, "127.9.9.9": true, "::1": true, "localhost": true, "LOCALHOST": true,
		"localhost.example": false, "127.0.0.1.example": false, "0.0.0.0": false, "10.0.0.1": false, "": false,
	} {
		if got := isLoopback(host); got != want {
			t.Errorf("isLoopback(%q) = %t, want %t", host, got, want)
		}
	}
}

// TestSplitScopes pins the two separators, and the scope that holds a comma.
func TestSplitScopes(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		granted   string
		requested []string
		want      []string
	}{
		"RFC 6749":               {"openid email", []string{"openid"}, []string{"openid", "email"}},
		"GitHub":                 {"read:user,user:email", []string{"read:user"}, []string{"read:user", "user:email"}},
		"none":                   {"", []string{"read:user"}, nil},
		"a scope with a comma":   {"a,b c", []string{"a,b"}, []string{"a,b", "c"}},
		"separators left behind": {" a,, b ", nil, []string{"a", "b"}},
	} {
		if got := splitScopes(tc.granted, tc.requested); !slices.Equal(got, tc.want) {
			t.Errorf("%s: splitScopes = %q, want %q", name, got, tc.want)
		}
	}
}

// TestReadKeysKeepsTheConfiguredFamily pins that the configuration picks the
// algorithm: each family's key is read for its own algorithm and no other.
func TestReadKeysKeepsTheConfiguredFamily(t *testing.T) {
	t.Parallel()
	enc := base64.RawURLEncoding
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	point, err := ec.PublicKey.Bytes()
	if err != nil {
		t.Fatalf("Bytes: %v", err)
	}
	edwards, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	members, ok := readDocument(fmt.Appendf(nil,
		`{"keys":[{"kty":"EC","crv":"P-256","kid":"ec","x":%q,"y":%q},{"kty":"OKP","crv":"Ed25519","kid":"ed","x":%q}]}`,
		enc.EncodeToString(point[1:33]), enc.EncodeToString(point[33:]), enc.EncodeToString(edwards)))
	if !ok {
		t.Fatal("the test's own document is not JSON")
	}
	for algorithm, want := range map[coretoken.Algorithm]string{
		coretoken.AlgorithmES256: "ec", coretoken.AlgorithmEdDSA: "ed",
		coretoken.AlgorithmRS256: "", coretoken.AlgorithmHS256: "",
	} {
		set, _ := readKeys(members, algorithm)
		if got := kids(set); got != want {
			t.Errorf("%s: kept %q, want %q", algorithm, got, want)
		}
	}
}

// kids joins the identifiers of a set.
func kids(set jwk.Set) string {
	joined := ""
	for _, key := range set.Keys() {
		joined += key.Kid()
	}
	return joined
}
