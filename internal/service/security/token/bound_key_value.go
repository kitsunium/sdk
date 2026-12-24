package token

// boundKeyValue is one JWK Set member with its verifying binding already
// derived, plus whether that derivation succeeded.
type boundKeyValue struct {
	// binding is the verifying key this member implies. It is meaningful only
	// when usable is true.
	binding verifyingKey
	// usable reports whether bindJWK accepted this member.
	//
	// A refused member keeps its place, because the bound on the candidates of
	// one kid counts what the publisher listed. Its binding is a nil interface:
	// asVerifyingKey sees to it, and TestABindRefusalIsANilInterface pins it.
	usable bool
}
