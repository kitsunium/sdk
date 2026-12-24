package app

import (
	"context"
	"net/http"
	"time"

	iapp "github.com/kitsunium/sdk/framework/internal/app"
	"github.com/kitsunium/sdk/pkg/v1/clock"
	"github.com/kitsunium/sdk/pkg/v1/observe/logger"
)

// SetCookie adds a Set-Cookie header to the HTTP response of the endpoint
// ctx serves. The framework fills what a cookie left zero with safe defaults — Path
// "/", HttpOnly, SameSite Lax, and Secure outside dev — so a session cookie
// is hardened unless the code says otherwise. In an in-process
// [Endpoint].Call there is no response: the cookie is dropped.
//
// HttpOnly is always set, and Secure always outside dev (and in dev for
// SameSite=None, which browsers require): a boolean has no "unset" a default
// could fill, and the framework chooses the hardened reading. A cookie set more than
// once in one response keeps its last value, and cookies set before an error
// are sent with the error — clearing a stale session on a 401 works.
func SetCookie(ctx context.Context, c *http.Cookie) {
	//: the implementation is framework/internal/app's; this facade only forwards.
	iapp.SetCookie(ctx, c)
}

// ClearCookie tells the browser to forget the cookie called name.
func ClearCookie(ctx context.Context, name string) {
	//: the implementation is framework/internal/app's; this facade only forwards.
	iapp.ClearCookie(ctx, name)
}

// Redirect answers the request ctx serves with a redirect to path, a path of
// this site with its query: 303 See Other without a body, whatever the
// endpoint's method, so that the browser follows it with a GET. The cookies
// the handler set go with it.
//
//	return app.Empty{}, app.Redirect(ctx, "/home")
//
// A path a browser could read as another site is refused with an [Invalid]
// carrying [CodeRedirectRefused], never repaired: one that does not begin
// with a single "/", or that holds a backslash, a space, a control character
// or anything else that is not printable ASCII — escape it first. The handler
// returns that error. The refusal does not name the path, which may come from
// the request.
//
// Only an endpoint whose response is [Empty] redirects — or a command
// or a query exposed on a route, with that result —: any other describes a
// JSON response, and is refused. So is a queued command, answered 202 before
// it runs. The last redirect accepted wins, an error the handler returns wins
// over it, and an operation called in process has no response: its redirect
// is dropped.
func Redirect(ctx context.Context, path string) error {
	//: the implementation is framework/internal/app's; this facade only forwards.
	return iapp.Redirect(ctx, path)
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
	//: the implementation is framework/internal/app's; this facade only forwards.
	return iapp.RedirectExternal(ctx, address)
}

// ClientIP returns the address of the client of the request ctx serves: the
// connection's peer, or — only when <PRODUCT>_TRUST_PROXY=on, and the peer is one
// of the proxies <PRODUCT>_TRUSTED_PROXIES lists — the first address of
// X-Forwarded-For, read from its right, outside that list. A peer outside the list
// is the client, whatever header it sends. It is "" outside an HTTP request.
func ClientIP(ctx context.Context) string {
	//: the implementation is framework/internal/app's; this facade only forwards.
	return iapp.ClientIP(ctx)
}

// UserAgent returns the User-Agent of the request ctx serves, clipped.
func UserAgent(ctx context.Context) string {
	//: the implementation is framework/internal/app's; this facade only forwards.
	return iapp.UserAgent(ctx)
}

// Now returns the app's time: the system clock, or the clock a test gave
// with [Clock]. Product code that compares with a deadline reads it rather
// than time.Now, so that a test's manual clock reaches it.
func Now(ctx context.Context) time.Time {
	//: the implementation is framework/internal/app's; this facade only forwards.
	return iapp.Now(ctx)
}

// NewTicker is a ticker of period d on the app's clock, for a loop written by
// hand ([Service].Go): a test's manual clock drives it like every timer the framework
// runs itself, where a time.Ticker would tick on the wall clock whatever the
// test does. It panics on a non-positive d, as time.NewTicker does.
func NewTicker(ctx context.Context, d time.Duration) clock.Ticker {
	//: the implementation is framework/internal/app's; this facade only forwards.
	return iapp.NewTicker(ctx, d)
}

// After is time.After on the app's clock.
func After(ctx context.Context, d time.Duration) <-chan time.Time {
	//: the implementation is framework/internal/app's; this facade only forwards.
	return iapp.After(ctx, d)
}

// Log returns the app's logger, for the node ctx runs inside. In dev, every
// record it writes inside a span is also kept beside that span, so the
// Studio shows a request's logs with its trace.
func Log(ctx context.Context) logger.Logger {
	//: the implementation is framework/internal/app's; this facade only forwards.
	return iapp.Log(ctx)
}

// RequestID returns the identifier of the request ctx serves: the X-Request-Id
// its caller sent — a short run of letters, digits, '.', '_' and '-', else
// ignored — or a UUIDv7 the framework minted. The response carries it as
// X-Request-Id, an error body as requestId, the span as http.request_id and the
// access record as request_id. It is "" outside an HTTP request.
func RequestID(ctx context.Context) string {
	//: the implementation is framework/internal/app's; this facade only forwards.
	return iapp.RequestID(ctx)
}
