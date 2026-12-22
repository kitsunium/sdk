package validation_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/kitsunium/sdk/pkg/v1/validation"
)

// TestFacadeAliasesTheDomain covers the surface the facade publishes: the
// aliases are the same types, and the delegations reach the engine.
func TestFacadeAliasesTheDomain(t *testing.T) {
	t.Parallel()
	rules := validation.All(
		validation.Required[string](),
		validation.Must(validation.Length(3, validation.Unbounded)),
	)
	report := rules(validation.RootPath, "")
	if len(report) != 2 {
		t.Fatalf("both rules must report, got %v", report)
	}
	first := report[0]
	if first.Code != validation.CodeRequired {
		t.Errorf("code = %v, want CodeRequired", first.Code)
	}
	if err := report.Err(); err == nil || !errors.Is(err, validation.Failed) {
		t.Errorf("Err = %v, want VALIDATION_FAILED", err)
	}
	if report := rules(validation.RootPath, "abcd"); !report.OK() {
		t.Errorf("a valid value must pass, got %v", report)
	}
}

// TestFacadePathHelpers pins the grammar the facade re-exports.
func TestFacadePathHelpers(t *testing.T) {
	t.Parallel()
	got := validation.JoinField(validation.JoinIndex(
		validation.JoinField("user", "addresses"), 2), "zip")
	if got != "user.addresses[2].zip" {
		t.Errorf("path = %q, want %q", got, "user.addresses[2].zip")
	}
}

// TestFacadeRefusalsStayTyped proves the ADR 0031 refusals survive the facade.
func TestFacadeRefusalsStayTyped(t *testing.T) {
	t.Parallel()
	if _, err := validation.Between(10, 1); err == nil {
		t.Error("an inverted interval must be refused through the facade too")
	}
	if _, err := validation.OneOf[string](); err == nil {
		t.Error("an empty allowed set must be refused")
	}
	_, err := validation.Struct[struct{ Name string }](validation.StructConfig{})
	if err != nil {
		t.Errorf("a legal type must compile, got %v", err)
	}
	_, err = validation.Struct[string](validation.StructConfig{})
	if err == nil || !strings.Contains(err.Error(), "struct") {
		t.Errorf("a non-struct target must be refused by name, got %v", err)
	}
}
