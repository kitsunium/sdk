package main

import (
	"context"
	"errors"
	"io"
	"net"

	"github.com/kitsunium/sdk/pkg/v1/net/server"
)

func exercise(ctx context.Context) (err error) {
	srv := server.New()
	srv.Group("echo", server.Listen("tcp", "127.0.0.1:0")).HandleFunc(func(_ context.Context, c server.Conn) error {
		var frame [4]byte
		if _, e := io.ReadFull(c, frame[:]); e != nil {
			return e
		}
		_, e := io.WriteString(c, string(frame[:]))
		return e
	})
	if err = srv.Start(ctx); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, srv.Shutdown(ctx)) }()
	c, err := new(net.Dialer).DialContext(ctx, "tcp", srv.State().Listeners[0].Address)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	deadline, _ := ctx.Deadline()
	if err = c.SetDeadline(deadline); err != nil {
		return err
	}
	for _, piece := range []string{"p", "ing"} {
		if _, err = io.WriteString(c, piece); err != nil {
			return err
		}
	}
	var frame [4]byte
	if _, err = io.ReadFull(c, frame[:]); err != nil {
		return err
	}
	if string(frame[:]) != "ping" {
		return errors.New("echo mismatch")
	}
	return nil
}
