package app

import (
	"context"
	"io"
	"net/http"
	"os"
	"runtime/debug"
	"slices"
	"sync/atomic"
	"time"

	"github.com/kitsunium/sdk/pkg/v1/observe/logger"
)

// A request's body is the caller's to send, at the pace it chooses: an
// endpoint that refuses a request does so before reading it, and one that
// holds a place in a bulkhead while it reads does so for a bounded time (ADR
// 0282).

// bodyInterrupt is how often a read of a body out of time is interrupted
// again: the server sets a deadline of its own before each read, which may
// land just after the interruption.
const bodyInterrupt time.Duration = 10 * time.Millisecond

// headerCheck is a check [CheckHeaders] gave.
type headerCheck func(ctx context.Context, headers http.Header) error

// timedBody is a request body that stops being read once it is out of time.
type timedBody struct {
	io.ReadCloser
	late atomic.Bool
}

// Read reads from the body, and nothing once it is out of time.
func (b *timedBody) Read(p []byte) (int, error) {
	if b.late.Load() {
		return 0, os.ErrDeadlineExceeded
	}
	return b.ReadCloser.Read(p)
}

// checkHeaderChecks says, at the declaration, that a check of the headers is
// nil.
func (e *EndpointService[Req, Resp]) checkHeaderChecks(s *Service, route string) {
	if slices.ContainsFunc(e.opts.headers, func(check headerCheck) bool { return check == nil }) {
		s.problem(e.decl, e.id, "endpoint.headers-nil", "route", route)
	}
}

// checkHeaders runs the endpoint's checks on a copy of the headers of r; a
// panic is an internal error.
func (e *EndpointService[Req, Resp]) checkHeaders(ctx context.Context, a *App, r *http.Request) (err error) {
	if len(e.opts.headers) == 0 {
		return nil
	}
	defer func() {
		if p := recover(); p != nil {
			logger.Error(ctx, a.log, "headers check panicked", logger.String("node", e.id), logger.Any("panic", p), logger.String("stack", string(debug.Stack())))
			err = NewError(http.StatusInternalServerError, WireInternal, "internal error")
		}
	}()
	for _, check := range e.opts.headers {
		if err := check(ctx, r.Header.Clone()); err != nil {
			return err
		}
	}
	return nil
}

// bodyTimeout is how long the endpoint waits for a whole body: its own bound,
// else DefaultBodyTimeout when a bulkhead holds a place meanwhile, else 0, no
// bound on the whole.
func (e *EndpointService[Req, Resp]) bodyTimeout() time.Duration {
	if e.opts.bodyTimeout > 0 {
		return e.opts.bodyTimeout
	}
	holds := func(p *policy) bool {
		_, bulkhead := p.guard.(*bulkheadGuard)
		return bulkhead
	}
	if slices.ContainsFunc(e.opts.policies, holds) {
		return DefaultBodyTimeout
	}
	return 0
}

// read decodes the request r into req, its body within the endpoint's bounds:
// a body that did not arrive in time is a 408.
func (e *EndpointService[Req, Resp]) read(ctx context.Context, a *App, w http.ResponseWriter, r *http.Request, req *Req) error {
	r = r.WithContext(ctx)
	within := e.bodyTimeout()
	if within <= 0 || !e.dec.hasBody || r.Body == nil || r.ContentLength == 0 {
		return e.dec.decode(w, r, e.maxBody(), req)
	}
	body := &timedBody{ReadCloser: r.Body}
	r.Body = body
	stop := body.expire(a, w, within)
	err := e.dec.decode(w, r, e.maxBody(), req)
	stop()
	if err == nil || !body.late.Load() {
		return err
	}
	leaveBody(w, r)
	return NewError(http.StatusRequestTimeout, WireTimeout, "the request body did not arrive in time").Wrap(err)
}

// expire marks the body late once within has passed on the app's clock, and
// interrupts the read that waits for it, until stop is called; stop returns
// once nothing of it runs.
//
// Goroutine lifecycle: one goroutine waits for the timer or for stop, which
// closes read; it closes ended, which stop waits for.
func (b *timedBody) expire(a *App, w http.ResponseWriter, within time.Duration) (stop func()) {
	_, clk := startOf(a)
	timer := clk.NewTimer(within)
	read, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		defer timer.Stop()
		select {
		case <-timer.C():
			b.late.Store(true)
			interruptReads(w, read)
		case <-read:
		}
	}()
	return func() {
		close(read)
		<-ended
	}
}

// interruptReads ends the read of the request's body in progress, again and
// again until read is closed. A writer that has no read deadline has no
// connection to wait on either.
func interruptReads(w http.ResponseWriter, read <-chan struct{}) {
	again := time.NewTicker(bodyInterrupt)
	defer again.Stop()
	for endReads(w) {
		select {
		case <-read:
			return
		case <-again.C:
		}
	}
}

// endReads makes every read of the request's connection fail from now on, and
// says whether it could.
func endReads(w http.ResponseWriter) bool {
	return http.NewResponseController(w).SetReadDeadline(time.Unix(1, 0)) == nil
}

// leaveBody leaves what remains of the body of r unread, by closing its
// connection after the answer: net/http reads up to 256 KiB of it otherwise,
// before the answer is sent and at the caller's pace, to use the connection
// again. HTTP/2 ends the stream alone, by itself.
func leaveBody(w http.ResponseWriter, r *http.Request) {
	if r.ProtoMajor != 1 || r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
		return
	}
	w.Header().Set("Connection", "close")
	// What net/http still reads after the answer fails at once: it does not
	// wait for the caller either.
	endReads(w)
}
