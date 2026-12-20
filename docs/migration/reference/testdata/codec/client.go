package main

import (
	"context"
	"errors"

	"github.com/kitsunium/sdk/pkg/v1/data/codec"
)

type sample struct{ Value int }

func exercise(_ context.Context) error {
	data, err := codec.Marshal(codec.JSON, sample{42})
	if err != nil {
		return err
	}
	if string(data) != "{\"Value\":42}" {
		return errors.New("JSON representation changed")
	}
	var got sample
	if err = codec.Unmarshal(codec.JSON, data, &got); err != nil {
		return err
	}
	if got.Value != 42 {
		return errors.New("JSON round trip")
	}
	if codec.Unmarshal(codec.JSON, []byte("{"), &got) == nil {
		return errors.New("truncated JSON accepted")
	}
	return nil
}
