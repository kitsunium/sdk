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

	"github.com/kitsunium/sdk/pkg/v1/clock"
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

// maxRest is how much of a body nobody read is read before its answer, as
// net/http bounds it for a connection it keeps.
const maxRest int64 = 256 << 10

// headerCheck is a check [CheckHeaders] gave.
type headerCheck func(ctx context.Context, headers http.Header) error

// routeBody is a route's request body: it knows whether its read began, and
// stops being read once it is out of time.
type routeBody struct {
	io.ReadCloser
	// begun is set by the first read.
	begun bool
	late  atomic.Bool
}

// Read reads from the body, and nothing once it is out of time.
func (b *routeBody) Read(p []byte) (int, error) {
	b.begun = true
	if b.late.Load() {
		return 0, os.ErrDeadlineExceeded
	}
	return b.ReadCloser.Read(p)
}

// routeBodyOf puts the body of r, when it has one, behind a routeBody: nil when
// there is nothing to read.
func routeBodyOf(r *http.Request) *routeBody {
	if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
		return nil
	}
	b := &routeBody{ReadCloser: r.Body}
	r.Body = b
	return b
}

// checkReading says, at the declaration, what is wrong with the options that
// judge a request before its body, or bound the body.
func (e *EndpointService[Req, Resp]) checkReading(s *Service, route string) {
	if slices.ContainsFunc(e.opts.headers, func(check headerCheck) bool { return check == nil }) {
		s.problem(e.decl, e.id, "endpoint.headers-nil", "route", route)
	}
	if e.opts.badBodyTimeout {
		s.problem(e.decl, e.id, "endpoint.body-timeout", "route", route)
	}
}

// checkNoReading says, at the declaration, that an implementation was given an
// option that judges a request: its port calls it in process, so the option
// would never run.
func (e *EndpointService[Req, Resp]) checkNoReading(s *Service) {
	if len(e.opts.headers) > 0 {
		s.problem(e.decl, e.id, "implement.request", "name", e.name, "option", "app.CheckHeaders")
	}
	if e.opts.bodyTimeout > 0 || e.opts.badBodyTimeout {
		s.problem(e.decl, e.id, "implement.request", "name", e.name, "option", "app.BodyTimeout")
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
// a body that did not arrive in time is a 408, even when its last byte came
// while the bound expired. The bound interrupts the connection, which net/http
// may then hold for lost, and its context with it: neither this request nor
// another may run on it. body is what routeBodyOf made of the body of r.
func (e *EndpointService[Req, Resp]) read(ctx context.Context, a *App, w http.ResponseWriter, r *http.Request, body *routeBody, req *Req) (err error) {
	if e.dec.hasBody && body != nil {
		// The time the body took is not the answer's.
		defer renewWrite(r.Context(), w)
		if within := e.bodyTimeout(); within > 0 {
			_, clk := startOf(a)
			stop := body.expire(clk, w, within)
			// Deferred: a decoder that panics must not leave the bound running
			// against the connection's next request.
			defer func() {
				stop()
				if body.late.Load() {
					closeAfter(w, r)
					err = NewError(http.StatusRequestTimeout, WireTimeout, "the request body did not arrive in time").Wrap(err)
				}
			}()
		}
	}
	return e.dec.decode(w, r.WithContext(ctx), e.maxBody(), req)
}

// expire marks the body late once within has passed on clk, and
// interrupts the read that waits for it, until stop is called; stop returns
// once nothing of it runs.
//
// Goroutine lifecycle: one goroutine waits for the timer or for stop, which
// closes read; it closes ended, which stop waits for.
func (b *routeBody) expire(clk clock.Timed, w http.ResponseWriter, within time.Duration) (stop func()) {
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
// again until read is closed. It cannot when w does not give
// http.ResponseController its connection's read deadline: the framework's own
// writers do, and a host that wraps them gives it by an Unwrap method.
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
func endReads(w http.ResponseWriter) bool { return readUntil(w, time.Unix(1, 0)) }

// readUntil makes every read of the request's connection fail once at has
// passed, and says whether it could.
func readUntil(w http.ResponseWriter, at time.Time) bool {
	return http.NewResponseController(w).SetReadDeadline(at) == nil
}

// closeAfter closes the connection of r after its answer, without waiting for
// what remains of its body. HTTP/2 ends the stream alone, by itself.
func closeAfter(w http.ResponseWriter, r *http.Request) {
	if r.ProtoMajor != 1 {
		return
	}
	w.Header().Set("Connection", "close")
	endReads(w)
}

// boundRest bounds what is read of a body the route left unread: over HTTP/1
// net/http reads up to 256 KiB of it before it sends the answer, to use the
// connection again, and nothing else bounds that read, since the server's
// bound is set by the reads of the handler. The rest is given one read bound
// of the server in all; past it the answer is sent and the connection closes.
// net/http clears the bound at the body's end, so the connection's next
// request does not have it.
func (b *routeBody) boundRest(w http.ResponseWriter, r *http.Request) {
	if r.ProtoMajor != 1 {
		return
	}
	within := httpRead
	if srv := serverOf(r.Context()); srv != nil && srv.ReadTimeout > 0 {
		within = min(within, srv.ReadTimeout)
	}
	if write := renewWrite(r.Context(), w); write > 0 {
		// The answer still has time to be written.
		within = min(within, write/2)
	}
	if b.lostOnClose(r) {
		b.readRest(w, within)
		return
	}
	readUntil(w, time.Now().Add(within))
}

// lostOnClose says whether the answer would be lost to a caller that sends
// its body before it reads: net/http neither reads the rest of a body of a
// known length whose request closes its connection, nor waits before it closes
// it, and a connection closed on unread bytes is reset. A body too large to be
// read here is left as it is, and so is one the caller waits to be asked for.
func (b *routeBody) lostOnClose(r *http.Request) bool {
	return r.Close && r.ContentLength > 0 && r.ContentLength <= maxRest && r.Header.Get("Expect") == ""
}

// readRest reads what remains of the body, for within in all: the server's
// bound on each read alone would let the caller choose how long it takes.
func (b *routeBody) readRest(w http.ResponseWriter, within time.Duration) {
	stop := b.expire(clock.System, w, within)
	defer stop()
	// The body's end, its bound and a caller that left all end it alike: the
	// connection closes after the answer.
	io.CopyN(io.Discard, b, maxRest)
}

// serverOf is the server that serves the request of ctx, nil when none does.
func serverOf(ctx context.Context) *http.Server {
	srv, _ := ctx.Value(http.ServerContextKey).(*http.Server)
	return srv
}

// renewWrite gives the answer the whole write bound of the server that serves
// the request of ctx, which net/http counts from the end of the request's
// headers, and returns it: 0 when there is none. HTTP/2 does not take back a
// bound that expired.
func renewWrite(ctx context.Context, w http.ResponseWriter) time.Duration {
	srv := serverOf(ctx)
	if srv == nil || srv.WriteTimeout <= 0 ||
		http.NewResponseController(w).SetWriteDeadline(time.Now().Add(srv.WriteTimeout)) != nil {
		return 0
	}
	return srv.WriteTimeout
}
