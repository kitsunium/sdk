// Package bson_test runs in its own test binary to isolate registration by import.
package bson_test

import (
	"errors"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/kitsunium/sdk/pkg/v1/app/config"
	// Inspect the SDK registry directly. The aggregate codec facade registers every format.
	corecodec "github.com/kitsunium/sdk/internal/core/data/codec"
	"github.com/kitsunium/sdk/pkg/v1/data/codec/bson"
)

// TestItReadsItsFormatThroughTheRegistry checks the public configuration path in a process with one codec.
func TestItReadsItsFormatThroughTheRegistry(t *testing.T) {
	t.Parallel()
	if got := corecodec.Available(); !slices.Equal(got, []corecodec.Format{bson.Format}) {
		t.Fatalf("registered formats = %v, want only %q", got, bson.Format)
	}
	doc, err := bson.Marshal(bson.D{{Key: "name", Value: "kit"}, {Key: "port", Value: int32(4000)}})
	if err != nil {
		t.Fatalf("Marshal = %v", err)
	}
	tree := fstest.MapFS{
		"app.bson": {Data: doc},
		"app.yaml": {Data: []byte("name: kit\n")},
	}
	values, err := config.FSSource(tree, bson.Format, "app.bson").Load()
	//: the format this package registers.
	if err != nil {
		t.Fatalf("FSSource(bson).Load() error = %v", err)
	}
	//: the document's value, decoded.
	if values["name"] != "kit" {
		t.Errorf("FSSource(bson).Load() = %v, want name=kit", values)
	}
	_, err = config.FSSource(tree, "yaml", "app.yaml").Load()
	//: a format no import registered is refused as such.
	if !errors.Is(err, config.SourceFailed) {
		t.Fatalf("FSSource(yaml).Load() error = %v, want SourceFailed", err)
	}
}
