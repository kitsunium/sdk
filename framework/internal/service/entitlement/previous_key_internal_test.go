// Internal tests: a machine whose roster still names the key it replaced.
package entitlement

import (
	"crypto/ed25519"
	"errors"
	"testing"
	"time"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
)

// rotatedFingerprint is the new key's, which the roster does not publish yet.
const rotatedFingerprint string = "SHA256:rotated"

// rotatingIdentity is an Identity that also offers the key it replaced, and
// counts what the engine asks it for.
type rotatingIdentity struct {
	// recordingIdentity is the current key.
	*recordingIdentity
	// printErr is what reading the current key's fingerprint fails with.
	printErr error
	// proveErr is what proving the current key fails with.
	proveErr error
	// previous and ok are what OfferPrevious answers.
	previous coreent.Identity
	ok       bool
	// asked is every subject OfferPrevious was called with, in order.
	asked []string
}

// Fingerprint reports the current key's fingerprint, or the row's refusal.
func (r *rotatingIdentity) Fingerprint(string) (string, error) {
	//: The case decides what the current key presents.
	return r.fingerprint, r.printErr
}

// ProvePossession counts the call and answers the row's outcome.
func (r *rotatingIdentity) ProvePossession(string) error {
	r.unbound++
	//: The case decides whether the current key is held.
	return r.proveErr
}

// OfferPrevious offers the replaced key, and records that it was asked for.
func (r *rotatingIdentity) OfferPrevious(subject string) (previous coreent.Identity, ok bool) {
	r.asked = append(r.asked, subject)
	//: The case decides whether there is one.
	return r.previous, r.ok
}

// _ asserts the double is an Identity and offers the sibling.
var (
	_ coreent.Identity        = (*rotatingIdentity)(nil)
	_ coreent.PreviousOfferer = (*rotatingIdentity)(nil)
)

// rotated is a machine presenting its new key, with previous behind it.
func rotated(previous coreent.Identity) *rotatingIdentity {
	//: The roster below names replayFingerprint, never this one.
	return &rotatingIdentity{
		recordingIdentity: &recordingIdentity{subject: sampleSubject, fingerprint: rotatedFingerprint},
		previous:          previous,
		ok:                true,
	}
}

// verifyRotating runs one Verify for identity, over a roster naming
// replayFingerprint for sampleSubject.
func verifyRotating(t *testing.T, identity coreent.Identity, now time.Time) (coreent.GrantValue, error) {
	t.Helper()
	vendorPub, vendorPriv, keyErr := ed25519.GenerateKey(nil)
	if keyErr != nil {
		t.Fatalf("generating vendor key: %v", keyErr)
	}
	served := signedBundle(t, vendorPriv, replaySeatedRoster(now.Add(-time.Minute), nil, false))
	//: The whole engine, so the answer is the one a caller gets.
	return NewServiceWithGetter(stubRoundTripper{bundle: served}, identity, vendorPub, &testProduct).Verify(now)
}

// TestVerify_PreviousKeyAccepted pins that the key the roster still names is
// accepted, on its own proof, and that the grant says so.
func TestVerify_PreviousKeyAccepted(t *testing.T) {
	//: A runner that can mint a token would send Verify down the CI path.
	t.Setenv(actionsTokenURLEnv, "")
	t.Setenv(actionsTokenBearerEnv, "")

	now := time.Now().Truncate(time.Second)
	plain := &recordingIdentity{subject: sampleSubject, fingerprint: replayFingerprint}
	bound := &recordingBoundIdentity{subject: sampleSubject, fingerprint: replayFingerprint}

	tests := []struct {
		name     string
		previous coreent.Identity
		// proofs is how many proofs of the previous key were asked for.
		proofs func() int
		reason string
	}{
		{name: "a three-method previous key", previous: plain, proofs: func() int { return plain.unbound }, reason: "the port the current key is held to"},
		{
			name:     "a previous key that can bind its proof",
			previous: bound,
			proofs: func() int {
				//: Bound to what the ROSTER publishes, and never asked the weaker question.
				if bound.unbound != 0 || len(bound.boundWith) != 1 || bound.boundWith[0] != replayFingerprint {
					return -1
				}
				return 1
			},
			reason: "binding is not lost on the way to the previous key",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			identity := rotated(tt.previous)
			grant, err := verifyRotating(t, identity, now)
			if err != nil {
				t.Fatalf("Verify() error = %v, want nil (%s)", err, tt.reason)
			}
			if !grant.PreviousKey {
				t.Errorf("grant.PreviousKey = false, want true (%s)", tt.reason)
			}
			if got := tt.proofs(); got != 1 {
				t.Errorf("proofs of the previous key = %d, want 1 (%s)", got, tt.reason)
			}
			//: A key the roster does not name is never asked to sign.
			if identity.unbound != 0 {
				t.Errorf("the current key was asked for %d proofs, want 0", identity.unbound)
			}
			if len(identity.asked) != 1 || identity.asked[0] != sampleSubject {
				t.Errorf("OfferPrevious was asked for %q, want exactly %q", identity.asked, sampleSubject)
			}
			//: Everything but the mark is what holding that key alone gives.
			want, wantErr := verifyRotating(t, stubIdentity{subject: sampleSubject, fingerprint: replayFingerprint}, now)
			if wantErr != nil {
				t.Fatalf("Verify() with the published key alone: error = %v, want nil", wantErr)
			}
			want.PreviousKey = true
			if grant != want {
				t.Errorf("grant = %+v, want %+v (%s)", grant, want, tt.reason)
			}
		})
	}
}

// TestVerify_PreviousKeyNotHeld pins the refusal of a previous key the roster
// names and the machine cannot prove: possession, and not a mismatch.
func TestVerify_PreviousKeyNotHeld(t *testing.T) {
	t.Setenv(actionsTokenURLEnv, "")
	t.Setenv(actionsTokenBearerEnv, "")

	tests := []struct {
		name     string
		previous coreent.Identity
	}{
		{name: "a three-method previous key", previous: stubIdentity{subject: sampleSubject, fingerprint: replayFingerprint, proveErr: coreent.ErrNoPossession}},
		{name: "a previous key that can bind its proof", previous: &recordingBoundIdentity{subject: sampleSubject, fingerprint: replayFingerprint, proveErr: coreent.ErrNoPossession}},
		{name: "a private half that is gone", previous: stubIdentity{subject: sampleSubject, fingerprint: replayFingerprint, proveErr: coreent.ErrNoLicense}},
		{name: "material that moved between the two calls", previous: &recordingBoundIdentity{subject: sampleSubject, fingerprint: replayFingerprint, proveErr: coreent.ErrKeyMismatch}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			grant, err := verifyRotating(t, rotated(tt.previous), time.Now().Truncate(time.Second))
			if !errors.Is(err, coreent.ErrNoPossession) {
				t.Errorf("Verify() error = %v, want ErrNoPossession: the roster names this key", err)
			}
			//: One answer: neither a mismatch nor a machine to enrol.
			if errors.Is(err, coreent.ErrKeyMismatch) || errors.Is(err, coreent.ErrNoLicense) {
				t.Errorf("Verify() error = %v, want nothing but ErrNoPossession", err)
			}
			if grant != (coreent.GrantValue{}) {
				t.Errorf("Verify() grant = %+v, want none", grant)
			}
		})
	}
}

// TestVerify_NoPreviousKeyUnchanged pins every case in which the sibling must
// change nothing: no previous key, one that is no help, and a current key that
// answers for itself.
func TestVerify_NoPreviousKeyUnchanged(t *testing.T) {
	t.Setenv(actionsTokenURLEnv, "")
	t.Setenv(actionsTokenBearerEnv, "")

	held := stubIdentity{subject: sampleSubject, fingerprint: replayFingerprint}

	tests := []struct {
		name string
		// identity builds the machine; it is asked for its previous key asked times.
		identity func() coreent.Identity
		asked    int
		// wantErr is the refusal, or nil for a grant from the current key.
		wantErr error
		reason  string
	}{
		{
			name:     "an identity without the sibling",
			identity: func() coreent.Identity { return stubIdentity{subject: sampleSubject, fingerprint: rotatedFingerprint} },
			wantErr:  coreent.ErrKeyMismatch,
			reason:   "a three-method port gets the answer it always got",
		},
		{
			name: "no previous key",
			identity: func() coreent.Identity {
				machine := rotated(nil)
				machine.ok = false
				return machine
			},
			asked:   1,
			wantErr: coreent.ErrKeyMismatch,
			reason:  "a machine that never rotated has nothing else to offer",
		},
		{
			name:     "a nil previous key offered as one",
			identity: func() coreent.Identity { return rotated(nil) },
			asked:    1,
			wantErr:  coreent.ErrKeyMismatch,
			reason:   "an implementation's mistake is not a panic in a licence check",
		},
		{
			name: "a previous key the roster does not name either",
			identity: func() coreent.Identity {
				return rotated(stubIdentity{subject: sampleSubject, fingerprint: "SHA256:older"})
			},
			asked:   1,
			wantErr: coreent.ErrKeyMismatch,
			reason:  "neither key is the published one",
		},
		{
			name: "a previous key that cannot be read",
			identity: func() coreent.Identity {
				return rotated(stubIdentity{subject: sampleSubject, printErr: coreent.ErrNoLicense})
			},
			asked:   1,
			wantErr: coreent.ErrKeyMismatch,
			reason:  "the refusal is about the key this machine presents",
		},
		{
			name: "a current key that cannot be read",
			identity: func() coreent.Identity {
				machine := rotated(held)
				machine.printErr = coreent.ErrNoLicense
				return machine
			},
			wantErr: coreent.ErrNoLicense,
			reason:  "a fault of the current key is reported, not worked around",
		},
		{
			name: "a current key that matches and is not held",
			identity: func() coreent.Identity {
				machine := rotated(held)
				machine.fingerprint, machine.proveErr = replayFingerprint, coreent.ErrNoPossession
				return machine
			},
			wantErr: coreent.ErrNoPossession,
			reason:  "the roster has caught up, so the previous key is no answer",
		},
		{
			name: "a current key that matches and lost its private half",
			identity: func() coreent.Identity {
				machine := rotated(held)
				machine.fingerprint, machine.proveErr = replayFingerprint, coreent.ErrNoLicense
				return machine
			},
			wantErr: coreent.ErrNoLicense,
			reason:  "the current key's refusal is the identity's own, unchanged",
		},
		{
			name: "a current key that matches",
			identity: func() coreent.Identity {
				machine := rotated(held)
				machine.fingerprint = replayFingerprint
				return machine
			},
			reason: "the current key comes first",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			identity := tt.identity()
			grant, err := verifyRotating(t, identity, time.Now().Truncate(time.Second))
			if machine, ok := identity.(*rotatingIdentity); ok && len(machine.asked) != tt.asked {
				t.Errorf("OfferPrevious was asked for %d times, want %d (%s)", len(machine.asked), tt.asked, tt.reason)
			}
			if grant.PreviousKey {
				t.Errorf("grant.PreviousKey = true, want false (%s)", tt.reason)
			}
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("Verify() error = %v, want %v (%s)", err, tt.wantErr, tt.reason)
				}
				return
			}
			if err != nil || grant.Subject != sampleSubject {
				t.Errorf("Verify() = (%+v, %v), want a grant for %q (%s)", grant, err, sampleSubject, tt.reason)
			}
		})
	}
}
