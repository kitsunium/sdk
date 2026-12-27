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
   order they are declared), the headers' checks, the body, the `validate` tags, the
   `Timeout`, the handler. The graph draws that order.

2. **`CheckHeaders(check)` judges a request's headers**, with or without `Auth`. It
   gets a copy of the headers, and a context that carries the caller. Its error is
   answered as a handler's. It runs after the limits, which therefore bound what it
   costs, as they did when a handler made the same check; a request it refuses has
   taken its token.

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
   `Bulkhead` and gives none. Past it the request is answered 408, and the place is
   free. An endpoint without a `Bulkhead` has no such bound unless it asks for one.

5. **A body left unread stays unread.** Over HTTP/1, `net/http` reads what is left of
   a body, up to 256 KiB, before it sends the answer, to use the connection again.
   A request refused before its body, or whose body ran out of time, is answered with
   `Connection: close` instead. This includes a refusal by the authentication. Over
   HTTP/2 only the stream ends.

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
- A request whose body is malformed, too large or against its `validate` tags takes a
  token. It cost the route a read, which is what the limit counts.
- A caller that leaves while its request waits for a token or a place (`MaxWait`) is
  noticed at the end of the wait when its body is still to be read: `net/http` watches
  a connection only once the body is read.
- A caller that asked for `100 Continue` and is refused is never told to send its
  body.
- A caller still sending its body when it is refused reads the whole answer,
  `Retry-After` included, if it reads while it sends, as Go's client does:
  `net/http` sends the answer, closes its side, and waits half a second before it
  closes the connection. This is not guaranteed to every caller. One that reads only
  after it has sent everything, and is still sending half a second later, may get a
  connection reset instead of the answer. So may one that asked for
  `Connection: close` itself, for which `net/http` does not wait. A body past
  `MaxBody` had the first of these limits already.
- The body's bound runs on the app's clock, so a test drives it. The read it ends is
  a socket's, interrupted by a deadline of the connection.

## Breaking changes

Two functions and one constant are added, and no signature changes. The behaviour of
a route changes for a user of the SDK:

- a request refused by a limit answers 429 or 503 where a malformed body used to
  answer 400, 413 or 415 first;
- a refused body takes a token, so a client that sends many of them reaches 429;
- on an endpoint with a `Bulkhead`, a body that takes more than a minute to arrive is
  answered 408: an endpoint that accepts long uploads gives its own `BodyTimeout`;
- a `Timeout` declared before a limit with `MaxWait` no longer counts that wait;
- over HTTP/1, a request with a body that is refused before it is read closes its
  connection;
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
- **Reading the rest of a refused body to keep the connection.** The answer would wait
  for the caller, which decides how long that takes.

## Deferred

- Setting `BodyTimeout` from the configuration, as the policies are.
- Judging a body as it arrives, a signature over its bytes for example.

## References

- RFC 9110 §15.5.9 (408), §10.1.1 (`Expect`), RFC 9112 §9.6 (closing a connection)
