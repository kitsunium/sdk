// Internal tests: the rights a grant includes.
package entitlement

import (
	"slices"
	"testing"
	"time"
)

// TestGrant_HasRight pins that a signed list is the whole of what it grants.
func TestGrant_HasRight(t *testing.T) {
	t.Parallel()

	verified := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name  string
		grant *GrantValue
		right string
		want  bool
	}{
		{name: "a right that is listed", grant: &GrantValue{VerifiedAt: verified, Rights: RightsOf("export", "report")}, right: "report", want: true},
		{name: "a right that is not", grant: &GrantValue{VerifiedAt: verified, Rights: RightsOf("export")}, right: "report"},
		{name: "beside a right nobody here knows", grant: &GrantValue{VerifiedAt: verified, Rights: RightsOf("later", "report")}, right: "report", want: true},
		{name: "another case is another name", grant: &GrantValue{VerifiedAt: verified, Rights: RightsOf("Report")}, right: "report"},
		{name: "part of a name", grant: &GrantValue{VerifiedAt: verified, Rights: RightsOf("report-all")}, right: "report"},
		{name: "a name that would spell two", grant: &GrantValue{VerifiedAt: verified, Rights: RightsOf("a\",\"report\nreport")}, right: "report"},
		{name: "an empty list", grant: &GrantValue{VerifiedAt: verified, Rights: RightsOf()}, right: "report"},
		{name: "an empty name, given and asked", grant: &GrantValue{VerifiedAt: verified, Rights: RightsOf("")}, right: ""},
		{name: "the zero grant of a refusal", grant: &GrantValue{}, right: "report"},
		{name: "no grant", right: "report"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := tt.grant.HasRight(tt.right); got != tt.want {
				t.Errorf("HasRight(%q) = %t, want %t", tt.right, got, tt.want)
			}
		})
	}
}

// Test_RightsValue_Names pins one spelling for one set of names, and that no list is not
// an empty one.
func Test_RightsValue_Names(t *testing.T) {
	t.Parallel()

	given := []string{"b", "", "a", "b"}
	rights := RightsOf(given...)
	if names, listed := rights.Names(); !listed || !slices.Equal(names, []string{"a", "b"}) {
		t.Errorf("Names() = %q, %t, want a and b, listed", names, listed)
	}
	if rights != RightsOf("a", "b") || rights == RightsOf("a") {
		t.Error("two lists compare by something else than their names")
	}
	if !slices.Equal(given, []string{"b", "", "a", "b"}) {
		t.Errorf("the caller's names became %q", given)
	}
	if names, listed := RightsOf().Names(); !listed || len(names) != 0 {
		t.Errorf("Names() of an empty list = %q, %t, want none, listed", names, listed)
	}
	if names, listed := (RightsValue{}).Names(); listed || names != nil {
		t.Errorf("Names() without a list = %q, %t, want none, not listed", names, listed)
	}
}
