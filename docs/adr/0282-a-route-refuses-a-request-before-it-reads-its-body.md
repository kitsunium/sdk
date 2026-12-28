# ADR 0282 — A route refuses a request before it reads its body

- **Status**: Proposed on 2026-12-27 — implemented in the same change (`framework/internal/app`, `framework/app`), for the owner to accept or refuse before it merges; revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2026-12-27
- **Deciders**: kitsunium maintainers
- **Area**: framework
- **Need**: decision
- **Related**: [ADR 0147](0147-the-framework-is-a-module-of-the-sdk-above-pkg.md) (the framework), [ADR 0090](0090-the-clock-port-carries-timers-and-every-sdk-wait-uses-it.md) (waits on an injected clock)

## Context

A route of the framework authenticated a request, decoded its body, then ran its
policies: `RateLimit`, `RateLimitPerClient`, `Bulkhead`, `Timeout`. A request that
a limit refused had been read and decoded first, up to `MaxBody`. The credentials
of `Auth` were the only thing judged before the body, so a route whose proof is in
another header, a webhook's signature identifier for example, read the body to
refuse it.

## Decision

1. **What can refuse without the body refuses before it.** A route runs:
   authentication, the limits (`RateLimit`, `RateLimitPerClient`, `Bulkhead`, in the
   order they are declared), the headers' checks, the parameters (path, query, headers,
   cookies), the body, the `validate` tags, the `Timeout`, the handler. The graph draws
   that order, the parameters and the body as one step.

2. **`CheckHeaders(check)` judges a request's headers**, with or without `Auth`. It
   gets a copy of the headers, and a context that carries the caller. Its error is
   answered as a handler's. It runs after the limits, which therefore bound what it
   costs, as they did when a handler made the same check; a request it refuses has
   taken its token. The implementation of a port has no request: given one, or a
   `BodyTimeout`, it stops the start.

3. **`Timeout` bounds the handler, and starts once the request is read and
   checked.** That is what it measured before. The time a body takes depends on its
   size and on the caller's network, not on the handler, and has a bound of its own.
   On a route its place among the options no longer matters: a wait for a token or
   for a place, bounded by `MaxWait`, is not counted in it.

4. **`Bulkhead` holds its place from before the body until the handler returns.**
   Releasing it during the read would mean a second decision after the body, which
   could then refuse a request already read. A place held while a body arrives needs
   a bound on the whole body, because the server bounds each read only:
   `BodyTimeout(d)`, and `DefaultBodyTimeout`, one minute, on an endpoint that has a
   `Bulkhead` and gives none. Past it the request is answered 408, its connection
   closes, and the place is free. The bound is judged once the body was decoded: one
   that expired as the last byte came is a 408 too, because the interruption of the
   read may have cancelled the context of the connection, which its next requests
   share. An endpoint without a `Bulkhead` has no such bound unless it asks for one; a
   bound that is not positive stops the start.

5. **An answer does not wait for ever for a body nobody reads.** Over HTTP/1,
   `net/http` reads what is left of a body, up to 256 KiB, before it sends the answer,
   to use the connection again. The server's bound on each read is set by the reads
   of the handler, so nothing bounded that one. When an endpoint answers without
   having read the body, whatever refused the request, the authentication included,
   the rest is given one read bound of the server, 30 seconds, in all. The answers
   given before a request reaches an endpoint, an unknown route or a cross-origin
   refusal, are not bounded here. A caller that
   finishes sending gets its answer on a connection it keeps; past the bound the
   answer is sent and the connection closes. `net/http` clears the bound at the
   body's end: the next request of the connection does not have it.

   `net/http` reads nothing of a body of a known length when its request closes the
   connection (`Connection: close`, or HTTP/1.0 by default), and closes at once: a
   caller still sending would get a connection reset instead of its answer. The
   endpoint reads that body itself then, up to 256 KiB and under the same bound.

   The server counts its write bound, one minute, from the end of the headers. Over
   HTTP/1 it is counted again from the end of the body, or from the refusal:
   otherwise the 408 of the default bound, and the answer to a body that took longer,
   could not be sent. HTTP/2, which the framework's own server does not serve, does not
   take back a bound that expired. A host that serves the app's handler with a write
   bound of its own, and lifted it for a request, sees it set again.

6. **An operation keeps its own policies where they were.** Those declared on a
   command or a query run on its input, by `Dispatch`, by `Ask` and through an
   exposure alike. Those given to `Expose` are the route's, and refuse before the
   body. Each policy runs once for a request: an operation limited on both sides
   takes one token of each bucket, as before. `Endpoint.Call` and the implementation
   of a port have no body to read, and keep their order: the `validate` tags, then
   the policies as declared.

## Consequences / Semantics

- A route that must refuse early gives its limits to `Expose`, not to the command.
  A limit on the command protects its handler from every caller.
- A request with a wrong parameter, or whose body is malformed, too large or against
  its `validate` tags, takes a token, with or without a body. Its 400 comes after the
  429 or the 503 of a limit.
- Slow callers hold places: as many of them as a `Bulkhead` has places hold them all
  while their bodies arrive, `BodyTimeout` at most, and the others are answered 503. A
  route open to everyone declares `RateLimitPerClient` before its `Bulkhead`, which
  bounds how often one client takes a place, and a `BodyTimeout` near what its bodies
  need.
- A headers' check that calls a service gives that call its own deadline. `Timeout`
  bounds the handler alone, and the departure of a caller whose request has a body is
  not seen before that body is read: `net/http` watches a connection only then. The
  check holds its place meanwhile. Without a body, the departure ends its context.
- For the same reason, a caller that leaves while its request, with a body, waits for a
  token or a place (`MaxWait`) is noticed after the wait. It keeps its turn in the
  queue until then, and one refused at the end of its wait for a place is recorded
  with that 503, not as a caller that left.
- A wrong parameter refuses the request before its body, so a request wrong in both is
  told of its parameter first.
- A caller that asked for `100 Continue` and is refused is never told to send its
  body.
- A caller refused while it sends a body of more than 256 KiB reads the whole answer,
  `Retry-After` included, if it reads while it sends, as Go's client does. When the
  body's length is declared, `net/http` sends the answer at once, closes its side, and
  waits half a second before it closes the connection; when it comes in chunks, it
  first reads 256 KiB of it, within the bound of point 5. A caller that reads only after
  it has sent everything may get a connection reset instead, and so may one whose
  request closes the connection, for which there is no wait. A body past `MaxBody` had
  the first of these limits already.
- The body's bound runs on the app's clock, so a test drives it. The read it ends is
  a socket's, interrupted by a deadline of the connection: a host that wraps the
  app's handler in a writer of its own gives that deadline by an `Unwrap` method, as
  `http.ResponseController` asks, or the bound cannot end a read in progress.

## Breaking changes

Two functions and one constant are added, and no signature changes. The behaviour of
a route changes for a user of the SDK:

- a request refused by a limit answers 429 or 503 where a malformed body used to
  answer 400, 413 or 415 first;
- a refused body takes a token, and so does a wrong parameter, on a route without a
  body too: a client that sends many of them reaches 429, which comes before their 400;
- on an endpoint with a `Bulkhead`, a body that takes more than a minute to arrive is
  answered 408: an endpoint that accepts long uploads gives its own `BodyTimeout`;
- a `Timeout` declared before a limit with `MaxWait` no longer counts that wait;
- a caller whose request has a body, and that leaves during a wait for a token or a
  place, is no longer seen to leave before the wait ends;
- the graph lists the limits before `decode` and `validate`.

`Dispatch`, `Ask`, `Call`, queued commands and ports do not change.

## Alternatives considered

- **`Timeout` around the read as well.** One bound instead of two. But a deadline
  chosen for a handler would refuse slow callers a route accepts today, and an
  endpoint with a `Bulkhead` and no `Timeout` would still have no bound.
- **`Bulkhead` around the handler only.** A slow caller would hold nothing, but the
  overflow would be refused after its body was read, which is what this ADR removes.
- **A bound on the whole body for every endpoint.** Nothing is held by a slow body
  where there is no `Bulkhead`, and uploads that work today would fail.
- **The limits of a command judged by its exposure, before the body.** They would run
  outside the command's span and transaction, and need a mark so as not to run twice.
  The exposure already takes the same options.
- **The headers' checks before the limits.** A costly check would then be free to
  repeat.
- **Closing the connection on every refusal.** The answer would leave at once, but a
  caller that reads its answer after it has sent its body, which reads it today, could
  get a connection reset instead, and every refused request would cost a connection.

## Deferred

- Setting `BodyTimeout` from the configuration, as the policies are.
- Judging a body as it arrives, a signature over its bytes for example.

## References

- RFC 9110 §15.5.9 (408), §10.1.1 (`Expect`), RFC 9112 §9.6 (closing a connection)
