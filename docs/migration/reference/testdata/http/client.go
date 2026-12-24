package main

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/kitsunium/sdk/pkg/v1/net/server"
)

func exercise(ctx context.Context) (err error) {
	listen := server.Listen("tcp", "127.0.0.1:0")
	refused := server.New()
	refused.Group("api", listen).HandleHTTP(http.NotFoundHandler())
	if e := refused.Start(ctx); !errors.Is(e, server.PlaintextRequired) {
		if e == nil {
			e = refused.Shutdown(ctx)
		}
		return errors.Join(errors.New("implicit plaintext was not refused as expected"), e)
	}
	srv := server.New()
	srv.Group("api", listen, server.Plaintext()).HandleHTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/status" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		if _, e := io.WriteString(w, "ready"); e != nil {
			panic(http.ErrAbortHandler)
		}
	}))
	if err = srv.Start(ctx); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, srv.Shutdown(ctx)) }()
	req, err := http.NewRequestWithContext(ctx, "GET", "http://"+srv.State().Listeners[0].Address+"/status", nil)
	if err != nil {
		return err
	}
	tr := &http.Transport{DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	res, err := tr.RoundTrip(req)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, res.Body.Close()) }()
	data, err := io.ReadAll(io.LimitReader(res.Body, 6))
	if err != nil {
		return err
	}
	if res.Proto != "HTTP/1.1" || res.StatusCode != 200 || string(data) != "ready" || res.Header.Get("Content-Type") != "text/plain" {
		return errors.New("unexpected HTTP response")
	}
	return nil
}
