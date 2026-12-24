package consumer_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/kitsunium/sdk/pkg/v1/errs"
)

func TestProviderContract(t *testing.T) {
	const private = "private-storage-address"
	spec := errs.WrapParams{
		Code: errs.Pack(errs.MinAppMajor, 1, 1, 1), Reason: "STORE_BUSY",
		Public: "please retry", Private: private, ExitCode: 75,
	}
	sentinel := errs.Define(spec, 503)
	if !errors.Is(sentinel, errs.Define(spec, 503)) {
		t.Fatal("matching identities must compare equal")
	}
	changed := spec
	changed.Reason = "DIFFERENT"
	if errors.Is(sentinel, errs.Define(changed, 503)) {
		t.Fatal("same code, different reason")
	}
	middle := fmt.Errorf("adapter: %w", sentinel)
	outer := errs.WrapParams{Code: errs.Pack(errs.FrameworkMajor, 1, 1, 2), Reason: "REQUEST_FAILED", Public: "request failed", Private: "diagnostic"}
	wrapped := errs.Wrap(middle, outer, errs.String("backend", private))
	if !errors.Is(wrapped, sentinel) || !errors.Is(wrapped, middle) || !errs.HasCode(wrapped, outer.Code) {
		t.Fatal("lost cause or trail")
	}
	if !errs.HasCode(errors.Join(errors.New("other"), wrapped), spec.Code) {
		t.Fatal("joined cause missing")
	}
	if code, ok := errs.CodeOf(wrapped); !ok || code != spec.Code {
		t.Fatalf("wrong origin %v", code)
	}
	if reason, ok := errs.ReasonOf(wrapped); !ok || reason != spec.Reason {
		t.Fatalf("wrong reason %q", reason)
	}
	if m, ok := errs.PublicOf(wrapped); !ok || m != spec.Public {
		t.Fatalf("unexpected public message %q", m)
	}
	if m, ok := errs.PrivateOf(wrapped); !ok || m != private {
		t.Fatal("lost operator diagnostic")
	}
	if errs.HTTPStatusOf(wrapped) != 503 || errs.ExitCodeOf(wrapped) != 75 {
		t.Fatal("lost status override")
	}
	rendered, err := json.Marshal(wrapped)
	if err != nil {
		t.Fatal(err)
	}
	for _, wire := range []string{string(rendered), wrapped.Error(), fmt.Sprintf("%v %+v %#v", wrapped, wrapped, wrapped)} {
		if strings.Contains(wire, private) {
			t.Fatal("private diagnostic escaped")
		}
	}
	original := errs.FieldsOf(wrapped)
	if len(original) != 1 || original[0].StringValue() != private {
		t.Fatal("field missing")
	}
	original[0] = errs.String("changed", "mutated")
	if errs.FieldsOf(wrapped)[0].StringValue() != private {
		t.Fatal("mutable metadata")
	}
}

func TestProviderBounds(t *testing.T) {
	spec := errs.WrapParams{Code: errs.Pack(errs.FrameworkMajor, 1, 1, 1), Reason: "REFUSED", Public: "request refused", Private: "diagnostic"}
	if got := errs.Define(spec, 0); errs.HTTPStatusOf(got) != 500 || errs.ExitCodeOf(got) != 70 || !errs.HasCode(got, spec.Code) {
		t.Fatal("wrong defaults")
	}
	for _, tc := range []struct {
		major        errs.Major
		status, exit int
		reason       string
	}{
		{0, 500, 0, "INVALID_CODE"},
		{62, 500, 0, "INVALID_CODE"},
		{128, 500, 0, "INVALID_CODE"},
		{63, 99, 1, "INVALID_WRAP_PARAMS"},
		{64, 600, 0, "INVALID_WRAP_PARAMS"},
		{64, 500, -1, "INVALID_WRAP_PARAMS"},
		{64, 500, 256, "INVALID_WRAP_PARAMS"},
		{63, 100, 1, "REFUSED"},
		{127, 599, 255, "REFUSED"},
	} {
		spec.Code = errs.Pack(tc.major, 1, 1, 1)
		spec.ExitCode = tc.exit
		result := errs.Define(spec, tc.status)
		if !errs.HasReason(result, tc.reason) {
			t.Errorf("%v: %v", tc, result)
		}
	}
	spec.Reason = "invalid"
	result := errs.Define(spec, 409)
	if !errs.HasReason(result, "INVALID_REASON") || errs.HTTPStatusOf(result) != 500 || errs.ExitCodeOf(result) != 70 {
		t.Fatal("validation error inherited provider overrides")
	}
}
