// Internal tests: the two dates a term ends by.
package entitlement

import (
	"errors"
	"testing"
	"time"
)

// Test_TermOf pins that a grace only ever moves an end later.
func Test_TermOf(t *testing.T) {
	t.Parallel()

	expires := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	later := expires.Add(time.Hour)
	tests := []struct {
		name             string
		expires, grace   time.Time
		wantGrace, wants time.Time
	}{
		{name: "no term and no grace"},
		{name: "a term alone", expires: expires, wants: expires},
		{name: "a grace after it", expires: expires, grace: later, wantGrace: later, wants: later},
		{name: "a grace that ends with it", expires: expires, grace: expires, wants: expires},
		{name: "a grace that ends before it", expires: expires, grace: expires.Add(-time.Hour), wants: expires},
		{name: "a grace after nothing", grace: later},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			term := TermOf(tt.expires, tt.grace)
			if term.ExpiresAt != tt.expires || term.GraceEndsAt != tt.wantGrace || term.EndsAt() != tt.wants {
				t.Errorf("TermOf() = %+v ending at %v, want %v, %v, %v", term, term.EndsAt(), tt.expires, tt.wantGrace, tt.wants)
			}
		})
	}
}

// Test_TermValue_State pins that a notice is a choice, and a term without an end never
// comes to one.
func Test_TermValue_State(t *testing.T) {
	t.Parallel()

	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		term   TermValue
		notice time.Duration
		want   TermState
	}{
		{name: "no term", notice: time.Hour, want: TermActive},
		{name: "no notice, a second before", term: TermOf(now.Add(time.Second), time.Time{}), want: TermActive},
		{name: "no notice, at the end", term: TermOf(now, time.Time{}), want: TermActive},
		{name: "a negative notice", term: TermOf(now, time.Time{}), notice: -time.Hour, want: TermActive},
		{name: "within the notice", term: TermOf(now.Add(time.Hour), time.Time{}), notice: time.Hour, want: TermExpiringSoon},
		{name: "outside the notice", term: TermOf(now.Add(time.Hour), time.Time{}), notice: time.Hour - 1, want: TermActive},
		{name: "in grace, no notice", term: TermOf(now.Add(-1), now), want: TermInGrace},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := tt.term.State(now, tt.notice); got != tt.want {
				t.Errorf("State() = %d, want %d", got, tt.want)
			}
		})
	}
}

// Test_RosterValue_CIEntitlementFor_grace pins that a seat serves through its grace, and
// that of two spellings the one that ends first still wins, grace included.
func Test_RosterValue_CIEntitlementFor_grace(t *testing.T) {
	t.Parallel()

	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	past := now.Add(-time.Hour)
	served := CIEntitlementValue{ExpiresAt: past, GraceEndsAt: now}
	lapsed := CIEntitlementValue{ExpiresAt: past, GraceEndsAt: now.Add(-1)}
	tests := []struct {
		name     string
		accounts map[string]CIEntitlementValue
		want     error
	}{
		{name: "the last instant of the grace", accounts: map[string]CIEntitlementValue{"github:42": served}},
		{name: "after the grace", accounts: map[string]CIEntitlementValue{"github:42": lapsed}, want: ErrCINotEntitled},
		{name: "both spellings in grace", accounts: map[string]CIEntitlementValue{"42": served, "github:42": served}},
		{name: "the legacy spelling without a grace", accounts: map[string]CIEntitlementValue{"42": {ExpiresAt: past}, "github:42": served}, want: ErrCINotEntitled},
		{name: "the prefixed spelling without a grace", accounts: map[string]CIEntitlementValue{"42": served, "github:42": {ExpiresAt: past}}, want: ErrCINotEntitled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			roster := &RosterValue{CIAccounts: tt.accounts}
			if _, err := roster.CIEntitlementFor("github:42", now); !errors.Is(err, tt.want) {
				t.Errorf("CIEntitlementFor() error = %v, want %v", err, tt.want)
			}
		})
	}
}
