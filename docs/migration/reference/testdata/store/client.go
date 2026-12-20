package main

import (
	"context"
	"errors"

	"github.com/kitsunium/sdk/pkg/v1/data/docstore"
	"github.com/kitsunium/sdk/pkg/v1/data/vfs"
)

type record struct {
	ID    string
	Value int
}

func exercise(_ context.Context) (err error) {
	fs, err := vfs.NewOS(".")
	if err != nil {
		return err
	}
	cfg := docstore.Config[record]{Key: func(v record) string { return v.ID }, FS: fs, Path: "records.json"}
	db, err := docstore.Open(cfg)
	if err != nil {
		return err
	}
	v := record{"a", 42}
	err = db.Insert(v)
	if err == nil && !errors.Is(db.Insert(record{"a", 43}), docstore.DocumentExists) {
		err = errors.New("duplicate key not refused")
	}
	if err = errors.Join(err, db.Close()); err != nil {
		return err
	}
	reopened, err := docstore.Open(cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, reopened.Close()) }()
	got, err := reopened.Get("a")
	if err != nil {
		return err
	}
	if got != v {
		return errors.New("reopened record changed")
	}
	return nil
}
