package app

import (
	"context"
	"net/http"
	"time"

	iapp "github.com/kitsunium/sdk/framework/internal/app"
)

// Empty is the request or the response of an endpoint that has none. An
// endpoint answering EmptyValue replies 204 No Content, or the redirect its
// handler asked for ([Redirect]).
type Empty = iapp.EmptyValue

// Endpoint is an HTTP endpoint with a typed request and a typed response.
// Declare it with [Service].Endpoint; call it from another service with
// [Endpoint].Call, which is how the diagram sees service-to-service calls.
type Endpoint[Req, Resp any] = iapp.EndpointService[Req, Resp]

// EndpointOption configures an endpoint.
type EndpointOption = iapp.EndpointConfigurer

// OperationOption configures an endpoint, a command or a query alike: the
// authentication it asks for ([Auth], [AuthOptional]) and the policies in
// front of its handler ([RateLimit], [RateLimitPerClient], [Timeout],
// [Bulkhead]).
type OperationOption = iapp.OperationOption

// Name overrides the endpoint's name, which otherwise is its handler's
// function name, or its route when the handler is a function literal.
func Name(name string) EndpointOption {
	//: the implementation is framework/internal/app's; this facade only forwards.
	return iapp.Name(name)
}

// MaxBody bounds the request body the endpoint reads. The default is
// [DefaultMaxBody].
func MaxBody(bytes int64) EndpointOption {
	//: the implementation is framework/internal/app's; this facade only forwards.
	return iapp.MaxBody(bytes)
}

// BodyTimeout bounds how long the endpoint waits for a whole request body to
// arrive, on the app's clock: past d the request is answered 408, its handler
// does not run and, over HTTP/1, its connection closes. Without it, only an
// endpoint with a [Bulkhead] bounds the whole body, at [DefaultBodyTimeout],
// because the call holds its place while its body arrives; any other bounds each
// read of it, as the server does. A d that is not positive stops the start, and
// so does a bound given to [Service.Implement], which has no request.
func BodyTimeout(d time.Duration) EndpointOption {
	//: the implementation is framework/internal/app's; this facade only forwards.
	return iapp.BodyTimeout(d)
}

// CheckHeaders gives the endpoint a check of a request's headers, made before
// a byte of its body is read: an error refuses the request, answered as a
// handler's is. It runs after the authentication, when the endpoint asks for
// one, and after [RateLimit], [RateLimitPerClient] and [Bulkhead], so that they
// bound what it costs; its context carries the caller ([UserID], [ClientIP]).
// Given more than once, the checks run in the order they were given.
//
// check reads a copy of the headers, and refuses by its error alone: [Redirect]
// refuses nothing there. [Timeout] does not end it, nor does the departure of a
// caller whose request has a body, seen once that body is read: a check that
// calls a service gives that call a deadline of its own. Without a body, the
// check's context ends when the caller leaves. A call made in process has no
// headers and is not checked: a rule that holds for every caller belongs to the
// operation, and a check given to [Service.Implement] stops the start.
func CheckHeaders(check func(ctx context.Context, headers http.Header) error) EndpointOption {
	//: the implementation is framework/internal/app's; this facade only forwards.
	return iapp.CheckHeaders(check)
}

// RateLimit puts a token bucket in front of the handler: perSecond tokens a
// second, up to burst at once. An empty bucket answers 429 at once — with
// Retry-After, the seconds the bucket needs to earn its next token —, or,
// given [MaxWait], once the token due within it did not come. It is the
// SDK's resilience rate limiter.
//
// On a route, it refuses before the request's body is read; a request whose body
// is refused afterwards has taken its token. A command or a query exposed on a
// route has the limits of its exposure, refused so, and its own, which run once
// its input is read, as they do in process.
//
// The values are the defaults of the operation's settings
// <service>-<kind>-<operation>-rate, -burst and -rate-wait, which config/<env>.* and
// <PRODUCT>_<NAME> override; a rate that is not above zero or a burst below
// one stops the start.
//
// IFACE-OPAQUE: the option is sealed — its method is unexported — so a caller
// only hands it to the declaration it configures.
func RateLimit(perSecond float64, burst int, opts ...RateLimitOption) OperationOption {
	//: the implementation is framework/internal/app's; this facade only forwards.
	return iapp.RateLimit(perSecond, burst, opts...)
}

// Timeout cancels the handler's context after d and answers 504. A caller
// that leaves first is no timeout: its request is recorded as 499, logged as
// information, and nothing it could read is written. It is the SDK's
// resilience timeout, on the app's clock.
//
// On a route, d starts once the request is read and checked, whatever the order
// the policies are given in: what bounds the body's arrival is [BodyTimeout].
//
// Given to a port's [Port].Guard, it is a deadline on each attempt of the port's
// call, the innermost of its policies: an attempt that outruns it fails with
// the SDK's TimeoutExceeded, which the port's breaker counts and its retry
// replays.
//
// d is the default of the operation's setting <service>-<kind>-<operation>-timeout
// — <service>-port-<name>-timeout for a port —, which config/<env>.* and
// <PRODUCT>_<NAME> override; one that is not positive stops the start.
//
// IFACE-OPAQUE: the option is sealed — its method is unexported — so a caller
// only hands it to the declaration it configures.
func Timeout(d time.Duration) TimeoutOption {
	//: the implementation is framework/internal/app's; this facade only forwards.
	return iapp.Timeout(d)
}

// Bulkhead caps how many requests the handler serves at once; the overflow
// answers 503 — at once, or, given [BulkheadQueue] and [MaxWait], once the
// queue is full or the wait ran out. It is the SDK's resilience bulkhead.
//
// On a route, it refuses before the request's body is read, and the place is held
// while [CheckHeaders] runs, while the body arrives, [BodyTimeout] at most, then
// while the handler runs. As many slow callers as there are places hold them all
// for that long: [RateLimitPerClient], given before it, bounds how often one
// client takes a place.
//
// The values are the defaults of the operation's settings
// <service>-<kind>-<operation>-bulkhead, -bulkhead-queue and -bulkhead-wait, which
// config/<env>.* and <PRODUCT>_<NAME> override; a bulkhead below one stops
// the start.
//
// IFACE-OPAQUE: the option is sealed — its method is unexported — so a caller
// only hands it to the declaration it configures.
func Bulkhead(maxConcurrent int, opts ...BulkheadOption) OperationOption {
	//: the implementation is framework/internal/app's; this facade only forwards.
	return iapp.Bulkhead(maxConcurrent, opts...)
}
