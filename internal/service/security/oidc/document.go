package oidc

import (
	"bytes"
	"encoding/json/jsontext"

	jsonv2 "encoding/json/v2"

	"github.com/kitsunium/sdk/internal/service/data/codec/strictjson"
)

// maxDocumentBytes bounds every response read from the provider. A discovery
// document or a key set is a few kilobytes; a token response holds an ID token
// a provider may fill with group names.
const maxDocumentBytes int64 = 1 << 20

// document is a JSON object somebody else wrote: its members are read one by
// one, by exact name, and the ones nobody asked for are ignored. A repeated
// member is refused when it is decoded (ADR 0102).
type document map[string]jsontext.Value

// readDocument decodes body as one JSON object. It reports ok and no error: the
// decoder's names what it choked on, and that can be a token.
func readDocument(body []byte) (members document, ok bool) {
	err := strictjson.Decode(bytes.NewReader(body), &members, maxDocumentBytes)
	//: a JSON null decodes to a nil map and is no object.
	return members, err == nil && members != nil
}

// has reports whether the member is present and not null.
func (d document) has(name string) bool {
	raw, found := d[name]
	//: null is how some providers write "absent".
	return found && raw.Kind() != 'n'
}

// text reads a string member. An absent one is ("", true); one of another type
// is ("", false).
func (d document) text(name string) (value string, ok bool) {
	//: absent is a verdict of its own, for the caller to judge.
	if !d.has(name) {
		//: nothing there.
		return "", true
	}
	//: jsonv2 refuses a value that is not a string.
	if err := jsonv2.Unmarshal(d[name], &value); err != nil {
		//: the wrong type.
		return "", false
	}
	//: the decoded text.
	return value, true
}

// texts reads an array of strings. An absent one is (nil, true).
func (d document) texts(name string) (values []string, ok bool) {
	//: absent is a verdict of its own, for the caller to judge.
	if !d.has(name) {
		//: nothing there.
		return nil, true
	}
	//: jsonv2 refuses anything but an array of strings.
	if err := jsonv2.Unmarshal(d[name], &values); err != nil {
		//: the wrong type.
		return nil, false
	}
	//: the decoded list.
	return values, true
}

// flag reads a boolean member; anything but true is false.
func (d document) flag(name string) bool {
	//: jsontext spells the kind of a literal by its first letter.
	return d.has(name) && d[name].Kind() == 't'
}
