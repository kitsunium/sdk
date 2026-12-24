# ADR 0274 — An endpoint that answers no body may redirect a browser

- **Status**: Proposed on 2026-12-24 — implemented in the same change (`framework/internal/app`, `framework/app`), for the owner to accept or refuse before it merges; revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2026-12-24
- **Deciders**: kitsunium maintainers
- **Area**: framework
- **Need**: decision
- **Related**: [ADR 0147](0147-the-framework-is-a-module-of-the-sdk-above-pkg.md) (the framework), [ADR 0270](0270-an-openid-connect-client-is-a-relying-party-and-nothing-else.md) (the sign-in whose two ends are redirects)

## Context

An endpoint of the framework answers JSON, a 204 or an error. A sign-in needs a
fourth answer: the first route sends the browser to the provider, the second
sends it back into the product. `security/oidc` runs the protocol between the
two, and a product on the framework could not write either route
(kitsunium/sdk#1725).

A redirect is also where two mistakes are easy: an address the browser reads as
another site than the code meant, and an address written to a log while it holds
a state, a nonce or a code.

## Decision

1. **Two functions, beside `SetCookie`.** `Redirect(ctx, path)` goes to a path of
   this site. `RedirectExternal(ctx, address)` goes to another one. The name says
   which was meant, so that a path taken from a request cannot leave the site by
   being given to the only function there is. Both are asked through the context,
   like a cookie: the handler's signature and its declared response do not change.

2. **The answer is 303 See Other, without a body, whatever the method** (RFC 9110
   §15.4.4): the browser follows it with a GET, and never sends a form again.
   `Cache-Control: no-store` stays, and the cookies set by the handler go with it.

3. **An address is accepted as written or refused, never repaired.** Both hold
   printable ASCII without a space or a backslash (RFC 3986 §2): a browser drops
   tabs and line feeds and reads a backslash as a slash (WHATWG URL, §4.4).
   A path begins with one `/` and not two, and has no scheme and no host. An
   address elsewhere is `https`, or `http` on a loopback host (RFC 8252 §7.3), with
   a host, without credentials (RFC 3986 §3.2.1), and with a port of 16 bits when it
   names one.

4. **A refusal is an error the handler returns**, under `CodeRedirectRefused`
   (`0.4.2.93`). A refused path is a 400: it often comes from the request, as the
   page to return to. Every other refusal is a 500: the caller cannot fix it. None
   quotes the address.

5. **An error wins over the redirect.** A handler that asked for one and then
   failed answers its error; the cookies are still sent.

6. **The last redirect accepted wins**, as the last value of a cookie does. A
   handler that sets a default destination and then a better one is ordinary code.
   A refused one changes nothing. This holds within one run of the handler: a
   handler run again, by the transaction its command opens and the database asks
   to retry, starts without the redirect of the run before, and nothing of that
   run may redirect any more, a goroutine it left running included.

7. **Only an endpoint whose response is `Empty` redirects.** Any other is refused
   (`REDIRECT_RESPONSE`). The graph, and what is made from it — the Studio, the
   generated documentation — describe an endpoint by its response type, read once
   when it is declared. `Empty` says "no body", and the graph says it by leaving
   the endpoint's `response` out, which was optional already: nothing they say is
   false, and no field has to be added for a reader to ignore.

8. **The redirect belongs to the run the request is for**: the endpoint's, or the
   one of the command or query it exposes. An operation called in process has no
   response, and its redirect is dropped, whether its caller serves a request or
   not: a callee does not replace its caller's answer, nor clear it, even when it is
   the same operation calling itself.

9. **A queued command cannot redirect** (`REDIRECT_QUEUED`). Its exposure answers
   202 before the command runs. The refusal says so where the handler asked for it,
   and its message is dead-lettered at once, because no retry can help.

10. **The address is written nowhere**: not in the access record, a span, a log or
    an error. They hold the status, 303.

## Consequences / Semantics

- A goroutine the handler left running may ask for a redirect while the answer is
  written. The redirect is kept under the lock and the seal of the cookies: it makes
  the answer whole, or is dropped. `Timeout` itself waits for its handler, and a
  handler it ended answers 504, whatever it asked for before.
- Each run of a handler carries a token of its own in its context, and the
  response keeps a redirect only from the run that holds it. A context kept from an
  earlier run is therefore harmless. An operation run without a request pays
  nothing for it.
- A function given to `Transact` inside a handler may run again within one run of
  that handler: rule 6's "last accepted wins" is what applies there.
- The checks run before anything else, also in process: a test that calls a
  handler without a server sees a refused path.
- The authentication handler does not redirect: it refuses with an error, and an
  endpoint that wants a page instead of a 401 is declared with `AuthOptional`.
- The request of a callback still holds the code and the state. Its fields are
  tagged `app:"secret"`, as the example does, and the framework redacts them.

## Breaking changes

Two functions and one code are added, and none changes. In the graph, an endpoint
whose response is `Empty` loses its `response`, an object without fields until now.
The field is `omitempty`, and readers already had to accept its absence.

## Alternatives considered

- **A response type, `app.RedirectTo`.** The graph would say which endpoints
  redirect. But an endpoint that redirects or answers 204, and a command that
  runs in process, would then return an HTTP answer as their result.
- **One function that accepts both.** An open redirect is then one unchecked
  variable away.
- **A redirect accepted on an endpoint with a JSON response.** The graph would
  promise a body the endpoint does not always send.
- **An error for a second redirect.** It would differ from cookies for no gain.
- **302, or the caller's choice of status.** 302 leaves the method to the browser
  (RFC 9110 §15.4.3); 307 sends the body again.

## Deferred

- Saying in the graph that an endpoint redirects, and where to. It takes a
  declaration, or the static analysis reading the call.

## References

- kitsunium/sdk#1725
- RFC 9110 §15.4.4, RFC 3986 §2 and §3.2.1, RFC 8252 §7.3
- WHATWG URL Standard §4.4, URL parsing
