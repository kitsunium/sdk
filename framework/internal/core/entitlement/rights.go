package entitlement

import (
	"encoding/json"
	"slices"
)

// noRights is the list that names nothing, as NewRightsValue writes it.
const noRights string = "[]"

// RightsValue is the list of rights a vendor signed for a license, or that none was
// signed.
//
// A right is a name, and what it opens is the product's to say. The zero value is no
// list, which restricts nothing: a license from before rights existed keeps all of them.
// A list that names nothing is another thing, and grants nothing.
//
// Two values compare equal when they name the same rights, whatever their order.
type RightsValue struct {
	// names is the JSON array of the sorted names, or empty for no list. A text and not
	// a slice, so that a grant stays comparable; JSON, so that no name can spell two.
	names string
}

// NewRightsValue is the list of the rights named, and with no name the list that grants
// nothing. An empty name is left out, and one given twice counts once.
func NewRightsValue(names ...string) RightsValue {
	kept := slices.DeleteFunc(slices.Clone(names), func(name string) bool { return name == "" })
	slices.Sort(kept)
	kept = slices.Compact(kept)
	//: Never the text of an absent list.
	if len(kept) == 0 {
		//: A list, and nothing in it.
		return RightsValue{names: noRights}
	}
	encoded, encodeErr := json.Marshal(kept)
	//: Texts always encode; the answer to the impossible is the strict one.
	if encodeErr != nil {
		//: A list, and nothing in it.
		return RightsValue{names: noRights}
	}
	//: One spelling for one set of names.
	return RightsValue{names: string(encoded)}
}

// Has reports whether these rights include name, byte for byte. Without a list every
// name is included.
func (r RightsValue) Has(name string) bool {
	names, listed := r.Names()
	//: Nothing was restricted, or this name was signed.
	return !listed || slices.Contains(names, name)
}

// Names returns the rights signed, sorted, and whether a list was signed at all. The
// slice is the caller's.
func (r RightsValue) Names() (names []string, listed bool) {
	//: The zero value.
	if r.names == "" {
		//: No list.
		return nil, false
	}
	//: Written by NewRightsValue alone. What could not be read would name nothing.
	if decodeErr := json.Unmarshal([]byte(r.names), &names); decodeErr != nil {
		//: Listed all the same, so nothing is granted.
		return nil, true
	}
	//: What the vendor signed.
	return names, true
}
