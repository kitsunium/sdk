package app

import (
	"context"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kitsunium/sdk/pkg/v1/clock"
	"github.com/kitsunium/sdk/pkg/v1/observe/logger"
)

// maxUserAgent bounds the user agent a handler reads: a session list shows
// it, and a header can be as long as a client likes.
const maxUserAgent int = 256

const (
	// redirectAllowed is an endpoint whose response is Empty.
	redirectAllowed redirectRule = iota
	// redirectHasBody is an endpoint that declares a response.
	redirectHasBody
	// redirectQueued is a queued command: its answer, 202, does not wait for
	// the handler.
	redirectQueued
)

// notOfThisSite is what a refused path answers its caller.
const notOfThisSite string = "the redirect is not to a path of this site"

// discardLogger is the logger of code running outside any app: it writes
// nothing.
var discardLogger = sync.OnceValue(func() logger.Logger {
	sink, err := logger.NewWriterSink(io.Discard)
	if err != nil {
		panic("app: the SDK refused a discarding sink: " + err.Error())
	}
	lg, err := logger.NewWithSink(logger.SinkConfig{Sink: sink, Encoder: logger.NewJSONEncoder(), MinLevel: logger.LevelError})
	if err != nil {
		panic("app: the SDK refused a discarding logger: " + err.Error())
	}
	return lg
})

// responseState is what a handler may add to the HTTP response it runs for,
// and what it may read about the request's client. The endpoint's HTTP path
// puts one in the handler's context; an in-process call has none.
type responseState struct {
	// mu guards cookies, location, owner and sealed: a goroutine the handler
	// left running may ask for a cookie or a redirect while the response is
	// written.
	mu      sync.Mutex
	cookies []*http.Cookie
	// location is where the handler sends the browser ([Redirect]), "" for
	// an answer of the endpoint's own.
	location string
	// sealed is set once the response is written: later cookies, and a later
	// redirect, are dropped.
	sealed bool
	// node is the endpoint the request is for, and operation the command or
	// the query it exposes, "" for none: they alone may redirect.
	node, operation string
	// owner is the run of one of them the response belongs to, the last one
	// that began, nil before any: only its redirect is kept.
	owner *responseRun
	// redirects says whether they may, or why not.
	redirects redirectRule
	clientIP  string
	userAgent string
}

// responseRun is one run of a handler for a request: a context carries the
// innermost, and it is what tells two runs of one node apart — an operation
// that calls itself, a run its transaction rolled back and the next one.
type responseRun struct {
	state *responseState
	// node is the operation that runs, "" until the endpoint's handler does.
	node string
	// inProcess is set on a run the request is not for: an operation called
	// by the one that answers, whatever its node.
	inProcess bool
}

type responseKey struct{}

// redirectRule says whether what a request is for may redirect it, decided by
// its declaration.
type redirectRule uint8

// The request-scoped helpers a handler uses: cookies, where the browser goes
// instead of an answer (ADR 0274), the client's address and user agent, the
// app's time and logger.

// SetCookie adds a Set-Cookie header to the HTTP response of the endpoint
// ctx serves. The framework fills what a cookie left zero with safe defaults — Path
// "/", HttpOnly, SameSite Lax, and Secure outside dev — so a session cookie
// is hardened unless the code says otherwise. In an in-process
// [EndpointService.Call] there is no response: the cookie is dropped.
//
// HttpOnly is always set, and Secure always outside dev (and in dev for
// SameSite=None, which browsers require): a boolean has no "unset" a default
// could fill, and the framework chooses the hardened reading. A cookie set more than
// once in one response keeps its last value, and cookies set before an error
// are sent with the error — clearing a stale session on a 401 works.
func SetCookie(ctx context.Context, c *http.Cookie) {
	if rs := responseStateOf(ctx); rs != nil && c != nil {
		rs.add(c)
	}
}

// ClearCookie tells the browser to forget the cookie called name.
func ClearCookie(ctx context.Context, name string) {
	SetCookie(ctx, &http.Cookie{Name: name, Value: "", MaxAge: -1})
}

// Redirect answers the request ctx serves with a redirect to path, a path of
// this site with its query: 303 See Other without a body, whatever the
// endpoint's method, so that the browser follows it with a GET. The cookies
// the handler set go with it.
//
//	return app.EmptyValue{}, app.Redirect(ctx, "/home")
//
// A path a browser could read as another site is refused with an [Invalid]
// carrying [CodeRedirectRefused], never repaired: one that does not begin
// with a single "/", or that holds a backslash, a space, a control character
// or anything else that is not printable ASCII — escape it first. The handler
// returns that error. The refusal does not name the path, which may come from
// the request.
//
// Only an endpoint whose response is [EmptyValue] redirects — or a command
// or a query exposed on a route, with that result —: any other describes a
// JSON response, and is refused. So is a queued command, answered 202 before
// it runs. The last redirect accepted wins, an error the handler returns wins
// over it, and an operation called in process has no response: its redirect
// is dropped.
func Redirect(ctx context.Context, path string) error {
	if !isSitePath(path) {
		return Invalid(notOfThisSite).Wrap(failure(CodeRedirectRefused, "REDIRECT_PATH", notOfThisSite, nil))
	}
	return redirectTo(ctx, path)
}

// RedirectExternal is [Redirect] to another site: the sign-in page of an
// identity provider, say. address is a whole https address, or an http one on
// this machine — localhost, 127.0.0.0/8, ::1 — for development; it names a
// host and no user, in printable ASCII. Any other is refused, with
// [CodeRedirectRefused], as the product's own failure.
//
// Never give it an address taken from the request: whoever wrote the link
// would choose where the browser goes. A page to return to is a path, given
// to [Redirect].
func RedirectExternal(ctx context.Context, address string) error {
	if !isSecureAddress(address) {
		return failure(CodeRedirectRefused, "REDIRECT_ADDRESS", "the redirect is not to an https address", nil)
	}
	return redirectTo(ctx, address)
}

// ClientIP returns the address of the client of the request ctx serves: the
// connection's peer, or — only when <PRODUCT>_TRUST_PROXY=on, and the peer is one
// of the proxies <PRODUCT>_TRUSTED_PROXIES lists — the first address of
// X-Forwarded-For, read from its right, outside that list. A peer outside the list
// is the client, whatever header it sends. It is "" outside an HTTP request.
func ClientIP(ctx context.Context) string {
	if rs := responseStateOf(ctx); rs != nil {
		return rs.clientIP
	}
	return ""
}

// UserAgent returns the User-Agent of the request ctx serves, clipped.
func UserAgent(ctx context.Context) string {
	if rs := responseStateOf(ctx); rs != nil {
		return rs.userAgent
	}
	return ""
}

// Now returns the app's time: the system clock, or the clock a test gave
// with [Clock]. Product code that compares with a deadline reads it rather
// than time.Now, so that a test's manual clock reaches it.
func Now(ctx context.Context) time.Time {
	return appClock(ctx).Now()
}

// NewTicker is a ticker of period d on the app's clock, for a loop written by
// hand ([Service.Go]): a test's manual clock drives it like every timer the framework
// runs itself, where a time.Ticker would tick on the wall clock whatever the
// test does. It panics on a non-positive d, as time.NewTicker does.
func NewTicker(ctx context.Context, d time.Duration) clock.Ticker {
	return appClock(ctx).NewTicker(d)
}

// After is time.After on the app's clock.
func After(ctx context.Context, d time.Duration) <-chan time.Time {
	return appClock(ctx).After(d)
}

// appClock is the clock of the app ctx runs in, or the system clock outside
// one.
func appClock(ctx context.Context) clock.Timed {
	if a := appOf(ctx); a != nil && a.clock != nil {
		return a.clock
	}
	return clock.System
}

// Log returns the app's logger, for the node ctx runs inside. In dev, every
// record it writes inside a span is also kept beside that span, so the
// Studio shows a request's logs with its trace.
func Log(ctx context.Context) logger.Logger {
	if a := appOf(ctx); a != nil && a.log != nil {
		return a.productLog().With(logger.String("node", currentNode(ctx)))
	}
	return discardLogger()
}

// responseStateOf is the response state an endpoint's context carries, nil
// outside one.
func responseStateOf(ctx context.Context) *responseState {
	if run := responseRunOf(ctx); run != nil {
		return run.state
	}
	return nil
}

// responseRunOf is the run an endpoint's context carries, nil outside one.
func responseRunOf(ctx context.Context) *responseRun {
	run, _ := ctx.Value(responseKey{}).(*responseRun)
	return run
}

// withResponseState returns ctx carrying rs, for the request r.
func withResponseState(ctx context.Context, a *App, r *http.Request, rs *responseState) context.Context {
	rs.clientIP, rs.userAgent = clientAddr(r, a.cfg.trustedProxies), clipRunes(r.UserAgent(), maxUserAgent)
	return context.WithValue(ctx, responseKey{}, &responseRun{state: rs})
}

// add keeps a copy of c, unless the response is already written.
func (rs *responseState) add(c *http.Cookie) {
	cp := *c
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if !rs.sealed {
		rs.cookies = append(rs.cookies, &cp)
	}
}

// write seals the response, adds the cookies to its headers — before the
// status line — and returns where the handler sends the browser, "" for
// nowhere. The cookies are hardened, the last one set winning for a name,
// path and domain. A cookie net/http would refuse is dropped and logged, by
// name only: its value is often a secret.
func (rs *responseState) write(ctx context.Context, w http.ResponseWriter, a *App) string {
	rs.mu.Lock()
	rs.sealed = true
	cookies, location := rs.cookies, rs.location
	rs.mu.Unlock()
	if len(cookies) == 0 {
		return location
	}
	dev := a.cfg.env == EnvDev
	var out []*http.Cookie
	slot := map[string]int{}
	for _, c := range cookies {
		h := harden(c, dev)
		if err := h.Valid(); err != nil {
			logger.Warn(ctx, a.log, "a cookie was dropped: its name, value, path or domain is not valid",
				logger.String("cookie", clip(h.Name)), logger.String("node", currentNode(ctx)))
			continue
		}
		id := h.Name + "\x00" + h.Path + "\x00" + h.Domain
		if i, ok := slot[id]; ok {
			out[i] = h
			continue
		}
		slot[id] = len(out)
		out = append(out, h)
	}
	for _, c := range out {
		w.Header().Add("Set-Cookie", c.String())
	}
	return location
}

// redirectTo keeps location for the response of the request ctx serves, when
// ctx runs the operation the request is for.
func redirectTo(ctx context.Context, location string) error {
	run := responseRunOf(ctx)
	if run == nil || run.inProcess || !run.state.answeredBy(currentNode(ctx)) {
		return nil
	}
	return run.redirect(location)
}

// answeredBy reports whether node is the operation the request is for: an
// operation it calls in process has no response of its own.
func (rs *responseState) answeredBy(node string) bool {
	return node != "" && (node == rs.node || node == rs.operation)
}

// redirect keeps location, unless the response is already written or belongs
// to a later run: a goroutine left by a run its transaction rolled back asks
// for nothing the next one answers.
func (r *responseRun) redirect(location string) error {
	rs := r.state
	switch rs.redirects {
	case redirectQueued:
		return failure(CodeRedirectRefused, "REDIRECT_QUEUED", "a queued command is answered before it runs: it cannot redirect", nil)
	case redirectHasBody:
		return failure(CodeRedirectRefused, "REDIRECT_RESPONSE", "an endpoint that declares a response cannot redirect", nil)
	case redirectAllowed:
	}
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if !rs.sealed && rs.owner == r {
		rs.location = location
	}
	return nil
}

// answering returns ctx for a run of node's handler. The run the request is
// for — the endpoint's, then the one of the command or the query it exposes —
// takes the response: what an earlier run asked for is dropped, and what it
// may still ask for with it. A run of the same nodes called in process, from
// inside one of those, takes nothing.
func answering(ctx context.Context, node string) context.Context {
	from := responseRunOf(ctx)
	if from == nil || !from.state.answeredBy(node) {
		return ctx
	}
	run := &responseRun{state: from.state, node: node, inProcess: !from.leadsTo(node)}
	if !run.inProcess {
		run.state.belongTo(run)
	}
	return context.WithValue(ctx, responseKey{}, run)
}

// leadsTo reports whether a run of node begun inside r is one the request is
// for: the endpoint's first, then, inside it, the operation it exposes.
func (r *responseRun) leadsTo(node string) bool {
	switch {
	case r.inProcess:
		return false
	case r.node == "":
		return node == r.state.node
	}
	return r.node == r.state.node && node == r.state.operation
}

// belongTo gives the response to run, without the redirect asked for before
// it, unless the response is already written.
func (rs *responseState) belongTo(run *responseRun) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if !rs.sealed {
		rs.owner, rs.location = run, ""
	}
}

// withoutResponse returns ctx for the handling of the queued command node:
// its caller was answered, and a redirect it asks for is refused.
func withoutResponse(ctx context.Context, node string) context.Context {
	return context.WithValue(ctx, responseKey{}, &responseRun{state: &responseState{node: node, redirects: redirectQueued, sealed: true}})
}

// redirected answers 303 to location, without a body (RFC 9110 §15.4.4).
func redirected(w http.ResponseWriter, location string) int {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Location", location)
	w.WriteHeader(http.StatusSeeOther)
	return http.StatusSeeOther
}

// isSitePath reports whether a browser reads raw as a path of this site.
func isSitePath(raw string) bool {
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || !isPlain(raw) {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "" && u.Host == "" && u.User == nil
}

// isSecureAddress reports whether raw is a whole https address, or an http
// one on this machine (RFC 8252 §7.3), with a host, a port that exists when it
// names one, and no credentials.
func isSecureAddress(raw string) bool {
	if !isPlain(raw) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.Hostname() == "" || u.User != nil || !isPort(u.Port()) {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && isThisMachine(u.Hostname())
}

// isPort reports whether port, as an address writes it, is one: 16 bits, which
// url.Parse does not check and a browser does. None written is the scheme's.
func isPort(port string) bool {
	if port == "" {
		return true
	}
	_, err := strconv.ParseUint(port, 10, 16)
	return err == nil
}

// isPlain reports whether raw holds only what a browser reads as written:
// printable ASCII, without a space — it drops tabs and line feeds, and trims
// the ends — and without a backslash, which it reads as a slash.
func isPlain(raw string) bool {
	return !strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r > '~' || r == '\\' })
}

// isThisMachine reports whether host is a loopback address or localhost.
func isThisMachine(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

// harden returns a copy of c with kit's defaults: Path "/", HttpOnly,
// SameSite Lax, and Secure outside dev.
func harden(c *http.Cookie, dev bool) *http.Cookie {
	h := *c
	if h.Path == "" {
		h.Path = "/"
	}
	h.HttpOnly = true
	if h.SameSite == 0 {
		h.SameSite = http.SameSiteLaxMode
	}
	if !dev || h.SameSite == http.SameSiteNoneMode {
		h.Secure = true
	}
	return &h
}

// clipRunes bounds s to n runes.
func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
