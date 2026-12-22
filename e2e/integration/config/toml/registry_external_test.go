// Package toml_test runs in its own test binary to isolate registration by import.
package toml_test

import (
	"errors"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/kitsunium/sdk/pkg/v1/app/config"
	// Inspect the SDK registry directly. The aggregate codec facade registers every format.
	corecodec "github.com/kitsunium/sdk/internal/core/data/codec"
	"github.com/kitsunium/sdk/pkg/v1/data/codec/toml"
)

// TestItReadsItsFormatThroughTheRegistry checks the public configuration path in a process with one codec.
func TestItReadsItsFormatThroughTheRegistry(t *testing.T) {
	t.Parallel()
	if got := corecodec.Available(); !slices.Equal(got, []corecodec.Format{toml.Format}) {
		t.Fatalf("registered formats = %v, want only %q", got, toml.Format)
	}
	tree := fstest.MapFS{
		"app.toml": {Data: []byte("name = \"kit\"\nport = 4000\n")},
		"app.bson": {Data: []byte{0x05, 0x00, 0x00, 0x00, 0x00}},
	}
	values, err := config.FSSource(tree, toml.Format, "app.toml").Load()
	//: the format this package registers.
	if err != nil {
		t.Fatalf("FSSource(toml).Load() error = %v", err)
	}
	//: the document's value, decoded.
	if values["name"] != "kit" {
		t.Errorf("FSSource(toml).Load() = %v, want name=kit", values)
	}
	_, err = config.FSSource(tree, "bson", "app.bson").Load()
	//: a format no import registered is refused as such.
	if !errors.Is(err, config.SourceFailed) {
		t.Fatalf("FSSource(bson).Load() error = %v, want SourceFailed", err)
	}
}
