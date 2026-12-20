// Package main checks error types before the API index drops private aliases.
package main

import "go/types"

// publicSDKPath limits the public error contract to the SDK facade.
const publicSDKPath string = "github.com/kitsunium/sdk/pkg/v1/"

// exposesKernelError examines the declaration itself. For a defined type,
// its public shape is checked once at its definition, avoiding cycles such
// as type Node struct { Next *Node }.
func exposesKernelError(obj types.Object) bool {
	t := obj.Type()
	if decl, ok := obj.(*types.TypeName); ok {
		switch x := decl.Type().(type) {
		case *types.Named:
			return privateConstraints(x.TypeParams()) || privateErrorType(x.Underlying())
		case *types.Alias:
			return privateConstraints(x.TypeParams()) || privateErrorType(x)
		}
	}
	return privateErrorType(t)
}

// privateErrorType follows aliases inside a signature without changing the
// spelling retained for docs/api. Ordinary named types keep their own identity.
func privateErrorType(t types.Type) bool {
	switch x := types.Unalias(t).(type) {
	case *types.Named:
		return privateNamedError(x)
	case *types.Map:
		return privateErrorType(x.Key()) || privateErrorType(x.Elem())
	case interface{ Elem() types.Type }:
		//: pointer, array, channel or slice.
		return privateErrorType(x.Elem())
	default:
		return privateDeclaration(x)
	}
}

// privateDeclaration checks composite declarations after stripping indirection.
func privateDeclaration(t types.Type) bool {
	switch x := t.(type) {
	case *types.Signature:
		return privateConstraints(x.TypeParams()) || privateTuple(x.Params()) || privateTuple(x.Results())
	case *types.Struct:
		return privateFields(x)
	case *types.Interface:
		return privateMethods(x)
	case *types.Union:
		return privateTerms(x)
	default:
		//: basic types and references to already checked type parameters.
		return false
	}
}

// privateNamedError checks both the exact owner and its instantiated arguments.
func privateNamedError(t *types.Named) bool {
	obj := t.Obj()
	if obj.Pkg() != nil && obj.Pkg().Path() == errsPath && obj.Name() == "Error" {
		return true
	}
	for arg := range t.TypeArgs().Types() {
		if privateErrorType(arg) {
			return true
		}
	}
	return false
}

// privateTuple covers both named and unnamed arguments and results.
func privateTuple(t *types.Tuple) bool {
	for v := range t.Variables() {
		if privateErrorType(v.Type()) {
			return true
		}
	}
	return false
}

// privateFields ignores implementation details hidden from callers.
func privateFields(t *types.Struct) bool {
	for field := range t.Fields() {
		if field.Exported() && privateErrorType(field.Type()) {
			return true
		}
	}
	return false
}

// privateMethods also checks embedded interface terms.
func privateMethods(t *types.Interface) bool {
	for method := range t.ExplicitMethods() {
		if method.Exported() && privateErrorType(method.Type()) {
			return true
		}
	}
	for embedded := range t.EmbeddedTypes() {
		if privateErrorType(embedded) {
			return true
		}
	}
	return false
}

// privateConstraints checks bounds at the declaration, never at recursive uses.
func privateConstraints(params *types.TypeParamList) bool {
	for param := range params.TypeParams() {
		if privateErrorType(param.Constraint()) {
			return true
		}
	}
	return false
}

// privateTerms checks every alternative of a union constraint.
func privateTerms(t *types.Union) bool {
	for term := range t.Terms() {
		if privateErrorType(term.Type()) {
			return true
		}
	}
	return false
}
