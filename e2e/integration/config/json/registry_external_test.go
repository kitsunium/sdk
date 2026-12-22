// Package json_test runs in its own test binary to isolate registration by import.
package json_test

import (
	"errors"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/kitsunium/sdk/pkg/v1/app/config"
	// Inspect the SDK registry directly. The aggregate codec facade registers every format.
	corecodec "github.com/kitsunium/sdk/internal/core/data/codec"
	"github.com/kitsunium/sdk/pkg/v1/data/codec/json"
)

// TestItReadsItsFormatThroughTheRegistry checks the public configuration path in a process with one codec.
func TestItReadsItsFormatThroughTheRegistry(t *testing.T) {
	t.Parallel()
	if got := corecodec.Available(); !slices.Equal(got, []corecodec.Format{json.Format}) {
		t.Fatalf("registered formats = %v, want only %q", got, json.Format)
	}
	tree := fstest.MapFS{
		"app.json": {Data: []byte("{\"name\":\"kit\",\"port\":4000}")},
		"app.bson": {Data: []byte{0x05, 0x00, 0x00, 0x00, 0x00}},
	}
	values, err := config.FSSource(tree, json.Format, "app.json").Load()
	//: the format this package registers.
	if err != nil {
		t.Fatalf("FSSource(json).Load() error = %v", err)
	}
	//: the document's value, decoded.
	if values["name"] != "kit" {
		t.Errorf("FSSource(json).Load() = %v, want name=kit", values)
	}
	_, err = config.FSSource(tree, "bson", "app.bson").Load()
	//: a format no import registered is refused as such.
	if !errors.Is(err, config.SourceFailed) {
		t.Fatalf("FSSource(bson).Load() error = %v, want SourceFailed", err)
	}
}
