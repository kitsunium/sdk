// Package token — the shape of a refused binding, pinned.
package token

import "testing"

// TestABindRefusalIsANilInterface pins that a refused binding reaches bindJWK's
// callers as a nil verifyingKey.
//
// Every family's bind function returns a VALUE type, so converting its zero
// result gives a NON-nil verifyingKey whose verify would dereference a nil key.
// jwk validates length, curve and point first, so no published key can reach
// those refusals today; the conversion goes through asVerifyingKey so that an
// edit which makes one reachable is a refusal and not a panic.
//
// MUTATION (2026-12-24): asVerifyingKey's refusal branch removed. Observed: the
// four rows fail with "a refused binding is a non-nil verifyingKey".
func TestABindRefusalIsANilInterface(t *testing.T) {
	t.Parallel()
	refusal := keyUnsuitable("refused by the test")
	for name, zero := range map[string]verifyingKey{
		"HS256": hs256Binding{}, "ES256": es256Verifying{},
		"EdDSA": ed25519Verifying{}, "RS256": rs256Verifying{},
	} {
		binding, err := asVerifyingKey(zero, refusal)
		if err == nil {
			t.Errorf("%s: the refusal was lost", name)
		}
		if binding != nil {
			t.Errorf("%s: a refused binding is a non-nil verifyingKey", name)
		}
	}
	if binding, err := asVerifyingKey(es256Verifying{}, nil); binding == nil || err != nil {
		t.Errorf("an accepted binding = (%v, %v), want it back", binding, err)
	}
}
