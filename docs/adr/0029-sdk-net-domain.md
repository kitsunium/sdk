# ADR 0029 — Network domain (`net`): unified inbound + outbound transport

- **Status**: Accepted
- **Date**: 2026-09-02
- **Deciders**: @kodflow
- **Amended by**: [ADR 0155](0155-every-layer-groups-its-packages-by-family-and-a-path-may-move-while-v0.md) — the facades move under `pkg/v1/net`
- **Amended by**: [ADR 0186](0186-a-plaintext-group-may-run-on-an-event-loop-and-its-http-is-a-profile-that-refuses.md) — D1, D2, D3 and D4: an opt-in, plaintext-only loop engine entered by `StreamGroup.HandleLoop`, and a restricted HTTP/1.1 profile for it
- **Amended by**: [ADR 0192](0192-a-datagram-socket-reads-coalesced-and-its-replies-may-leave-per-batch.md) — the datagram engine reads with UDP GRO, one `Packet` a datagram of a coalesced message, and a group's replies may leave per batch (`BatchReplies`)
- **Amended**: 2026-11-11 (#1331) — the shards of an address asked as `host:0` share the port the first drew (§Amendment 2026-11-11)
- **Amended**: 2026-11-12 (#1330) — an address another process holds is refused before the shards, and shared only on `ShareAddress` (§Amendment 2026-11-12)
- **Related**: ADR 0016 (proc — the one-sibling/many-facades precedent), ADR 0018
  (portability — the build-bar/runtime-bar contract and the `x/sys` ban),
  ADR 0026 (resilience — bulkhead/timeout policies reused here), ADR 0027
  (metrics), ADR 0028 (config — typed load), ADR 0013 (crypto — the redacting
  `Key` precedent), ADR 0005/0006 (error codes)
- **Amends**: widens the `internal/core` purpose statement with an 11th sibling
- **Area**: net
- **Need**: decision

## Context

The SDK has ten domains and **not one line of network code**. Verified on
`origin/main` (`6fff7e1`):

- `crypto/tls` — **zero occurrences repo-wide**, production or test.
- `net.Listen("tcp", …)` — **never called in production code**. The repo has
  never bound a TCP port. The only listener creation is
  `net.FileListener` (adopting an inherited fd, `service/proc/sdlisten`) and
  `net.ListenUnixgram` (the sd_notify supervisor socket).
- `net.PacketConn` — zero occurrences.
- `http.Server` — zero occurrences outside four `httptest` call sites.

Every outbound path (`writer/nettransport`, `logger/sink/syslog`,
`writer/journald`) is a bespoke `net.Dial` seam, and `nettransport/CLAUDE.md`
states plainly that *"native TLS is a future addition"*.

Two consumers are pushing on this at once:

1. **A server need** — the owner wants one server abstraction covering TCP, UDP,
   Unix stream and datagram, TLS and mTLS, with pluggable, groupable handlers:
   *"la même chose partout, que ça marche parfaitement, et pouvoir y claquer des
   handlers très facilement."*
2. **A client need** — the first real downstream (`5gc-mcp`) calls two upstream
   APIs over HTTPS with mutual authentication. It is writing a throwaway
   `internal/httpx` because the SDK offers nothing, and it reports the exact
   trap the SDK should close: `x509.CertPool.AppendCertsFromPEM` returns a
   boolean that everyone ignores, so an empty or malformed CA bundle silently
   yields a pool that verifies nothing.

Both faces need the *same matter*: TLS identity, per-phase deadlines, size
caps, metrics, structured call logging, and an enforceable policy hook. Building
them as two unrelated packages would duplicate that substrate and let it drift.

## Decision

### D1 — One core sibling, `internal/core/net`, on the `proc` precedent

`net` becomes the **11th `internal/core` sibling** and owns a single error
block, `0.2.11.*`. It follows ADR 0016's shape exactly: **one core package
declaring every port, value type and sentinel; many service implementations;
many `pkg/v1` facades.** `proc` is the model — one `0.2.6.*` block serves
`exec`/`signal`/`reaper`/`rlimit`/`cgroup`/`sdnotify`/`sdlisten` and five public
facades. Service implementations and facades declare **zero** new codes; they
`errs.Wrap` the core sentinels.

**No registry.** Like `proc` and `resilience`, there is one canonical
implementation per primitive; a runtime plug-in registry would be
over-abstraction.

**Where the line falls, precisely.** "Every value type" is meant literally, and
it is the half of D1 easiest to let slide. `ClientConfig` and
`IdentityFileParams` are declared in `internal/core/net`, not in the service
packages that consume them: a consumer decodes a network stanza against the
contract layer alone, and `IdentityFileParams` stays beside `IdentityParams` so
disk- and memory-sourced material cannot be held to different standards — the
very split this domain exists to prevent. Both started in `internal/service/net`
and were moved once the asymmetry was pointed out.

The **engine handles do not follow them**, and that is not a concession. `Client`
and `Server`, the `StreamGroup` / `PacketGroup` handles, and the `Option` /
`GroupOption` closures are the implementation itself — the `*http.Client`, the
listener set, the lifecycle state. Core has no counterpart for them to alias.
Creating one would mean hoisting `net/http` and the listener engine into the
contract layer, which erases the core/service boundary instead of enforcing it,
or returning interfaces from `New` and cascading that through `Group`'s fluent
builder into a `pkg/v1` surface that cannot gain a method after v1.0.0. So
`pkg/v1/{client,server}` alias those five names out of `internal/service/net`
deliberately, exactly as `pkg/v1/logger` aliases `Builder` and `pkg/v1/cgroup`
aliases `Option`. `pkg/CLAUDE.md` §Conventions states the general rule.

Inside `internal/core/net` the stdlib is imported as `stdnet "net"` so a reader
never has to disambiguate the package's own name.

```
internal/core/net/          ports + value types + every 0.2.11.* sentinel
internal/service/net/
├── tlsid/                  TLS/mTLS material loading (files and memory)
├── client/                 guarded HTTP client + policy-enforcing RoundTripper
└── server/                 the listener engine (stream + datagram + adapters)
pkg/v1/tlsid/               facade — TLS identity
pkg/v1/client/              facade — outbound
pkg/v1/server/              facade — inbound
```

### D2 — Goroutine-per-connection on the runtime netpoller

The server keeps **one goroutine per accepted connection**, scheduled by Go's
own netpoller. It does **not** adopt an event-loop architecture
(`gnet`, `cloudwego/netpoll`).

This is not a convenience choice, it is a correctness one:

1. **TLS and mTLS are hard requirements.** `crypto/tls` is written against
   blocking `net.Conn` semantics. The event-loop libraries either do not support
   TLS at all or bolt on a partial re-implementation that lags the stdlib on
   protocol and CVE coverage. A TLS stack we do not control is a security
   liability the SDK will not take on.
2. **The netpoller already *is* the event loop.** Go's runtime multiplexes every
   socket through `epoll`/`kqueue` and parks the goroutine; the "one goroutine
   per connection" cost is a ~4 KiB growable stack and a scheduler entry, not a
   thread and not a syscall. The event-loop libraries' advantage is avoiding
   *goroutine stack* memory, and it only becomes material past several hundred
   thousand **idle** connections — a regime none of the owner's projects are in.
3. **Interoperability is the product.** `net/http`, `crypto/tls`, `database/sql`
   drivers and every `io.Reader`/`io.Writer` in the ecosystem speak `net.Conn`.
   An event loop forfeits all of it and forces a bespoke handler dialect.

The optimisation budget goes where it actually pays at our scale: accept-path
contention, per-connection allocation, and datagram syscall amortisation (D5).

### D3 — Do not reimplement HTTP; adapt to it

`net/http` is a mature, heavily optimised HTTP/1.1 + HTTP/2 implementation with
a decade of hardening. Rewriting it would be a **regression**, not an
optimisation: we would inherit responsibility for request smuggling defences,
`Expect: 100-continue`, chunked trailers, HTTP/2 flow control and HPACK,
`CONNECT`, and the entire CVE stream — to lose, not gain, throughput.

The domain therefore ships an **adapter**: our unified listener, our limits, our
TLS identity, our metrics and our drain, with `http.Server` mounted on top. The
bridge is a `net.Listener` implementation whose `Accept` pops from a channel fed
by our accept path; `http.Server.Serve` consumes it. Cost is one channel
hand-off per **connection** (not per request), which is noise next to a TCP
handshake — and D9 measures it rather than asserting it.

```go
group.HandleHTTP(mux)   // http.Handler served over our listener, limits, TLS, drain
```

### D4 — Reuse the SDK; invent nothing that exists

| Need | Reused |
|---|---|
| per-connection object pooling | `internal/kernel/recycler.Pool[T]` |
| read/write scratch buffers | `internal/kernel/buffer` (`*[]byte`, 64 KiB discard cap) |
| accept/poll goroutine lifecycle | `internal/kernel/worker` (`Start`, `Every`, `Stop`) |
| hot-swappable limits | `internal/kernel/snapshot.Value[T]` |
| connection ceiling | a reject-mode channel semaphore — the bulkhead's shape, held explicitly (amended 2026-09-11: it WAS `pkg/v1/resilience.NewBulkhead`, but a Runner holds its slot for exactly one call, and a hijacked connection outlives the call that admitted it; the slot is now handed to the socket and returned by its Close) |
| per-connection / per-request deadline | `pkg/v1/resilience.NewTimeout` |
| inbound admission rate | `pkg/v1/resilience.NewRateLimiter` |
| counters / histograms | `pkg/v1/metrics` |
| structured logs | `pkg/v1/logger` |
| typed errors | `pkg/v1/errs` |
| typed configuration | `pkg/v1/config` (`json` tags — the only mapping mechanism) |
| socket activation | `pkg/v1/sdlisten` — the server **adopts inherited listeners** |
| shutdown signal | `pkg/v1/signal.Notify` |

Two gaps in the reused surface are recorded as consequences, not worked around
silently:

- **`sdlisten.Listeners()` returns `[]net.Listener` only.** Datagram socket
  activation is unimplemented upstream. The server adopts inherited *stream*
  listeners today and builds `net.FilePacketConn` from `sdlisten.Files()` for
  the datagram case; promoting that into `sdlisten` is left to a follow-up.
- **`pkg/v1/metrics` was label-free when this ADR was written** (ADR 0027 deferred labels); it now carries labelled series with a bounded cardinality, so a per-connection dimension is expressible — subject to that bound.
  Per-listener and per-group dimensions are therefore encoded **into the
  instrument name** (`net.server.<group>.conns.accepted`). When ADR 0027 grows
  labels, the names collapse into labels — a facade-internal change.

### D5 — Optimisations are implemented *and measured*, never assumed

| Technique | Mechanism | Status |
|---|---|---|
| `SO_REUSEPORT` shards | N independent listeners on one address, one accept loop each — removes accept-mutex contention | **spiked green** (below) |
| datagram batch read | `recvmmsg` — N datagrams per syscall | **spiked green** (below) |
| per-connection reuse | `recycler.Pool` + `kernel/buffer`; zero steady-state allocation on the serve path | to measure |
| `TCP_NODELAY`, backlog, keep-alive | `net.ListenConfig` / `net.TCPConn` | stdlib defaults `TCP_NODELAY` on; backlog + keep-alive are ours |
| per-phase deadlines | read-header / read-body / write / idle, set per phase, not once per connection | design |
| no `any` on the hot path | typed structs and concrete generics throughout | design |

**Both risky mechanisms were spiked against the real kernel before this ADR was
written**, because ADR 0018 forbids declaring a syscall done on a green
compile:

```
REUSEPORT OK: two listeners bound to 127.0.0.1:40235
RECVMMSG OK: received 3 datagrams in ONE syscall
```

#### The `x/sys` collision — and why the ban survives

`golang.org/x/sys` is **banned SDK-wide** (ADR 0016 §Dependency discipline,
ADR 0018). The idiomatic batch-read path, `golang.org/x/net/ipv4`'s
`PacketConn.ReadBatch`, transitively imports `golang.org/x/sys/unix` — so the
obvious implementation is not available to us.

The ban holds, and ADR 0018's own precedent supplies the answer: *"native
backends use raw stdlib `syscall` with the ABI constants and struct layouts
hand-defined and cited in the source."* The spike confirms this is sufficient:

- `syscall.SYS_RECVMMSG` (299), `syscall.Msghdr`, `syscall.Iovec` and
  `syscall.MSG_WAITFORONE` **are** in the stdlib on Linux. Only `struct mmsghdr`
  itself must be declared in-tree (it is `Msghdr` plus a `uint32` length and tail
  padding — 64 bytes, asserted by `unsafe.Sizeof`).
- `syscall.SO_REUSEPORT` is **absent** from the stdlib and is hand-defined with
  its header citation (`15` on Linux per `include/asm-generic/socket.h`; `0x200`
  on Darwin and the BSDs).
- The fd is reached through `(*net.UDPConn).SyscallConn()` and driven inside
  `RawConn.Read`, so returning `false` on `EAGAIN` parks the goroutine on the
  **netpoller** exactly like a normal read. Batching does not cost us
  integration with the runtime.

Per ADR 0018 both mechanisms are build-tag split with an `_other.go` floor:
batch read degrades to a `ReadFrom` loop, and `SO_REUSEPORT` degrades to a
single listener with N accept goroutines. Degradation is **reported in
`State()`**, never silent. Note this is a *different mechanic for the same
capability*, not a missing capability, so it does **not** return
`UnsupportedPlatform`.

### D6 — TLS identity is an opaque, redacting value type

Modelled on `internal/core/crypto.Key` and `internal/core/writer.CredentialValue`
— value receivers, every secret field unexported, a validating constructor that
defensive-copies, and `String()`/`GoString()` returning a constant marker so
neither `%v`/`%s` nor `%#v` can leak material.

The constructor **fails loudly where the stdlib is silent**: a PEM bundle that
yields no usable certificate is `TLS_MATERIAL_INVALID`, never an empty pool that
verifies nothing. `MinVersion` defaults to **TLS 1.3** and rejects anything below
TLS 1.2. Material loads from **files or memory** — the in-memory path is what
lets a consumer source certificates from a secret manager.

### D7 — Outbound policy is enforced in the `RoundTripper`

The single most important client requirement: read-only is a **code guarantee,
not a convention**. `Policy.Allow` is evaluated inside the `RoundTripper`, below
every call site, so no forgotten check can bypass it. A caller cannot construct a
request that skips the policy, because the policy lives under the transport.

The client also ships per-phase timeouts (dial, TLS handshake, response headers,
total), a response-body size cap via `io.LimitReader`, a redirect cap, default
headers, and a `CallHook` fired once per outbound call with method, host, path,
status, byte count and duration.

### D8 — Error block `0.2.11.*`

Core PP octet **11** is the next free core slot (2–10 allocated, 16/17 reserved
for `logger`). Every sentinel is declared in `internal/core/net`; service and
facade layers wrap, never define.

| Code | Const | Reason | Exit |
|---|---|---|---|
| 0.2.11.1 | `CodeListenFailed` | `LISTEN_FAILED` | 69 |
| 0.2.11.2 | `CodeInvalidAddress` | `INVALID_ADDRESS` | 64 |
| 0.2.11.3 | `CodeUnsupportedNetwork` | `UNSUPPORTED_NETWORK` | 64 |
| 0.2.11.4 | `CodeServerClosed` | `SERVER_CLOSED` | 69 |
| 0.2.11.5 | `CodeAlreadyStarted` | `ALREADY_STARTED` | 70 |
| 0.2.11.6 | `CodeNotStarted` | `NOT_STARTED` | 70 |
| 0.2.11.7 | `CodeHandlerMissing` | `HANDLER_MISSING` | 64 |
| 0.2.11.8 | `CodeHandlerPanic` | `HANDLER_PANIC` | 70 |
| 0.2.11.9 | `CodeConnLimitReached` | `CONN_LIMIT_REACHED` | 75 |
| 0.2.11.10 | `CodeDrainTimeout` | `DRAIN_TIMEOUT` | 75 |
| 0.2.11.11 | `CodeGroupUnknown` | `GROUP_UNKNOWN` | 64 |
| 0.2.11.12 | `CodeGroupDuplicate` | `GROUP_DUPLICATE` | 64 |
| 0.2.11.13 | `CodeSocketAdoptFailed` | `SOCKET_ADOPT_FAILED` | 71 |
| 0.2.11.14 | `CodePacketTooLarge` | `PACKET_TOO_LARGE` | 65 |
| 0.2.11.15 | `CodeTLSMaterialInvalid` | `TLS_MATERIAL_INVALID` | 78 |
| 0.2.11.16 | `CodeTLSHandshakeFailed` | `TLS_HANDSHAKE_FAILED` | 69 |
| 0.2.11.17 | `CodeRequestDenied` | `REQUEST_DENIED` | 77 |
| 0.2.11.18 | `CodeResponseTooLarge` | `RESPONSE_TOO_LARGE` | 65 |
| 0.2.11.19 | `CodeCallFailed` | `CALL_FAILED` | 69 |
| 0.2.11.20 | `CodeTooManyRedirects` | `TOO_MANY_REDIRECTS` | 69 |

0.2.11.21–255 reserved.

### D9 — Performance is proven, not claimed

`*_bench_test.go` + `BENCH.md` per package, comparing:

- our TCP server against a bare `net.Listener` accept loop — the surcharge must
  be indistinguishable;
- our HTTP adapter against `net/http` standing alone — same;
- batch datagram read against a `ReadFrom` loop;
- `SO_REUSEPORT` sharded accept against a single shared listener.

**If `SO_REUSEPORT` shows no gain on the measuring machine, `BENCH.md` will say
so.** A measurement that contradicts the design is reported, not buried.

## Public API

### `pkg/v1/tlsid` — shared by both faces

```go
type Identity = corenet.IdentityValue // opaque; String/GoString are "<redacted>"

type Params struct {
    CertPEM           []byte // leaf + intermediate chain
    KeyPEM            []byte
    RootsPEM          []byte // CAs used to verify the peer
    ClientCAPEM       []byte // server side: CAs allowed to present client certs
    ServerName        string
    MinVersion        uint16 // 0 -> TLS 1.3; below TLS 1.2 is refused
    NextProtos        []string
    RequireClientCert bool   // server side: turns TLS into mTLS
}

// Declared in core beside Params, not in the service package that reads the
// files: both describe the material an identity is built from (D1).
type FileParams = corenet.IdentityFileParams // { CertFile, KeyFile, RootsFile,
//   ClientCAFile, ServerName string; MinVersion uint16; NextProtos []string;
//   RequireClientCert bool }

func New(p Params) (Identity, error)      // in-memory material
func Load(p FileParams) (Identity, error) // from disk

func (i Identity) ClientConfig() *tls.Config
func (i Identity) ServerConfig() *tls.Config
func (i Identity) IsZero() bool
```

### `pkg/v1/client` — outbound

```go
type RequestInfo = corenet.RequestValue // { Method, Scheme, Host, Path string }
type CallInfo    = corenet.CallValue    // { Method, Host, Path, Status, Bytes, Duration, Err }
type Policy      = corenet.Policy       // interface { Allow(RequestInfo) error }
type PolicyFunc  = corenet.PolicyFunc
type CallHook    = corenet.CallHook     // func(CallInfo)

// Declared in core beside the inbound half's LimitsValue / TimeoutsValue (D1).
type Config = corenet.ClientConfig
// { BaseURL string; DialTimeout, HandshakeTimeout, ResponseTimeout,
//   TotalTimeout Duration; MaxResponseSize int64; MaxRedirects int;
//   DefaultHeaders map[string]string }

// The handle itself stays in the service layer, aliased here (D1).
type Client = svcclient.Client

type Option func(*options)
func WithIdentity(id tlsid.Identity) Option
func WithPolicy(p Policy) Option
func WithCallHook(h CallHook) Option
func WithLogger(lg logger.Logger) Option
func WithMeter(m metrics.Meter) Option
func WithConfig(cfg Config) Option

func New(opts ...Option) (*Client, error)
func (c *Client) Do(ctx context.Context, req *http.Request) (*http.Response, error)
func (c *Client) Get(ctx context.Context, path string) (*http.Response, error)
func (c *Client) HTTP() *http.Client   // escape hatch: policy still enforced

// Ready-made policies
func AllowMethods(methods ...string) Policy
func AllowPaths(anchored ...*regexp.Regexp) Policy
func DenyPaths(anchored ...*regexp.Regexp) Policy
func AllowAll() Policy
func Policies(ps ...Policy) Policy // conjunction: every policy must allow
```

`Client.HTTP()` returns an `*http.Client` whose `Transport` is the guarded
`RoundTripper`. Handing that to a third-party SDK keeps the guarantee — which is
precisely why the check lives in the transport.

### `pkg/v1/server` — inbound

```go
// Two handler natures.
type Conn interface {
    net.Conn
    ID() uint64
    Group() string
    Buffer() []byte // connection-scoped scratch, valid until ServeConn returns
}
type Packet interface {
    Data() []byte   // valid until ServePacket returns
    From() net.Addr
    To() net.Addr
    ID() uint64
    Group() string
    Reply(b []byte) (int, error)
}

type ConnHandler interface   { ServeConn(ctx context.Context, c Conn) error }
type PacketHandler interface { ServePacket(ctx context.Context, p Packet) error }

type ConnHandlerFunc   func(ctx context.Context, c Conn) error
type PacketHandlerFunc func(ctx context.Context, p Packet) error

// One generic middleware shape for both natures.
type Middleware[H any] func(next H) H
func Chain[H any](h H, mws ...Middleware[H]) H // mws[0] is outermost

// Lifecycle
func New(opts ...Option) (*Server, error)
func (s *Server) Group(name string, opts ...GroupOption) (*StreamGroup, error)
func (s *Server) PacketGroup(name string, opts ...GroupOption) (*PacketGroup, error)
func (s *Server) Start(ctx context.Context) error    // bind + accept, returns once bound
func (s *Server) Serve(ctx context.Context) error    // Start, block, then Shutdown
func (s *Server) Shutdown(ctx context.Context) error // stop accepting, drain to ctx deadline
func (s *Server) Close() error                       // immediate
func (s *Server) State() State
func (s *Server) Addrs() []net.Addr

func (g *StreamGroup) Use(mws ...Middleware[ConnHandler])
func (g *StreamGroup) Handle(h ConnHandler)
func (g *StreamGroup) HandleFunc(f ConnHandlerFunc)
func (g *StreamGroup) HandleHTTP(h http.Handler)     // the D3 adapter
func (g *PacketGroup) Use(mws ...Middleware[PacketHandler])
func (g *PacketGroup) Handle(h PacketHandler)

// Options
func Listen(network, addr string) GroupOption   // tcp, tcp4/6, udp, unix, unixgram, unixpacket
func Adopt(names ...string) GroupOption         // systemd socket activation
func TLS(id tlsid.Identity) GroupOption
func MaxConns(n int) GroupOption
func Shards(n int) GroupOption                  // 0 = auto (GOMAXPROCS when SO_REUSEPORT is available)
func Backlog(n int) GroupOption
func BatchSize(n int) GroupOption               // datagram recvmmsg batch
func ReadTimeout(d time.Duration) GroupOption
func WriteTimeout(d time.Duration) GroupOption
func IdleTimeout(d time.Duration) GroupOption
func HandshakeTimeout(d time.Duration) GroupOption
func MaxPacketSize(n int) GroupOption
func WithLogger(lg logger.Logger) Option
func WithMeter(m metrics.Meter) Option
func WithDrainTimeout(d time.Duration) Option
func WithConfig(cfg Config) Option

// Ready-made middlewares
func Recover() Middleware[ConnHandler]  // HANDLER_PANIC, never kills the process
func LogConns(lg logger.Logger) Middleware[ConnHandler]
func RateLimit(r resilience.Runner) Middleware[ConnHandler]
```

Ergonomics target:

```go
srv, _ := server.New(server.WithLogger(lg), server.WithMeter(m))

api, _ := srv.Group("api",
    server.Listen("tcp", ":8443"),
    server.Listen("unix", "/run/api.sock"),
    server.TLS(id), server.MaxConns(10_000), server.IdleTimeout(30*time.Second))
api.Use(server.Recover(), server.LogConns(lg))
api.HandleHTTP(mux)

dns, _ := srv.PacketGroup("dns", server.Listen("udp", ":53"), server.BatchSize(64))
dns.Handle(resolver)

_ = srv.Serve(ctx) // drains on ctx cancellation
```

### Concurrency model

- One goroutine per accept shard; one per connection; one per datagram-read
  shard. Datagram handlers run on the read goroutine by default (no hand-off,
  no allocation) and on a worker pool only when `BatchSize > 1` **and** the
  handler is declared blocking.
- `Shutdown` closes listeners first (unblocking `Accept`), flips the phase to
  `Draining`, then waits for the active-connection count to reach zero or for
  `ctx` to expire — mirroring `service/proc/exec.handle.Stop`, the SDK's only
  existing ctx+grace precedent. Overrun is `DRAIN_TIMEOUT`; connections are then
  closed hard.
- Per-connection state is pooled; handlers **must not** retain `Conn`, `Packet`
  or `Buffer()` past return — the same contract `logger.Builder` already carries.

### Configuration

`Config` uses `json` tags only, because `pkg/v1/config` decodes through a JSON
round-trip. A `Duration` value type marshals both `"30s"` and raw nanoseconds,
since `time.Duration` alone would force operators to write `30000000000` in YAML.

## Consequences

- 11th core sibling; `internal/core` purpose statement widened. `docs/error-codes.yaml`,
  the root `CLAUDE.md` ledger and every touched package `CLAUDE.md`/`README.md`
  are updated in the same change set (rule 11).
- **The SDK gains its first `crypto/tls` and `net/http` dependencies.** Both are
  stdlib, so the dep-light invariant is untouched and `pkg` consumers pull no
  vendor code.
- New emitter package ⇒ `audit_srcs` filegroup in `internal/core/net/BUILD.bazel`
  **and** an entry in `//:audit_sources`, else the block is unaudited.
- Windows: no `SO_REUSEPORT`, no Unix datagram sockets, no fd inheritance.
  Sharding degrades to N accept goroutines; the rest returns the uniform
  `UnsupportedPlatform` per ADR 0018. Every package keeps an `_other.go` floor so
  the cross-compile matrix stays green on all 8 GOOS.
- `sdlisten` datagram activation and `metrics` labels are recorded gaps (D4).

## Alternatives considered

- **Event-loop server (`gnet`, `cloudwego/netpoll`).** Rejected — D2: no
  trustworthy TLS, no `net.Conn` interoperability, and the memory advantage only
  materialises past ~10^5 idle connections. It would also add a vendor
  dependency to a domain that is otherwise pure stdlib.
- **Reimplementing HTTP.** Rejected — D3: strictly a regression in correctness
  and security for no throughput gain.
- **`golang.org/x/net/ipv4` for `ReadBatch`.** Rejected — it transitively imports
  `golang.org/x/sys`, banned SDK-wide. Raw stdlib `syscall` with cited constants
  is the ADR 0018 precedent and the spike proves it suffices.
- **Two separate domains (`server` and `client`) with duplicated TLS/timeout
  plumbing.** Rejected — they share the substrate; two copies would drift, and
  the redaction/validation rules would end up enforced in one and not the other.
- **Two separate ADRs.** Rejected — the decision *is* the shared substrate. The
  layering, the code block and the value types are one choice; splitting them
  across two records would duplicate context and invite divergence. Follow-up
  native backends get their own ADR when they land.
- **Putting the TLS identity in `internal/core/crypto`.** Rejected — `crypto`
  owns algorithm registries (AEAD/Hasher/Signer/MAC/KDF). A `*tls.Config`
  builder is transport plumbing that happens to carry key material; it belongs
  with the transport that consumes it. The *redaction pattern* is reused
  verbatim.
- **A plug-in registry of transports.** Rejected — one canonical implementation
  per primitive (the `proc`/`resilience` no-registry precedent).
- **`Conn` as a concrete pooled struct rather than an interface.** Rejected —
  assigning a pointer to an interface does not allocate, so the interface is
  free, and it keeps the pooled type unexported and swappable.

## Delivery order

Sequenced so the real consumer is unblocked first.

1. `core/net` value types + the `0.2.11.*` block; `service/net/tlsid`;
   `pkg/v1/tlsid`.
2. `service/net/client` + `pkg/v1/client` — the policy-enforcing transport.
3. `service/net/server` stream engine (TCP/Unix/TLS/mTLS) + `pkg/v1/server`.
4. Datagram engine with batch read; `SO_REUSEPORT` sharding.
5. HTTP adapter; socket activation; benchmarks + `BENCH.md`.

## References

- Impl: `internal/core/net/`, `internal/service/net/{tlsid,client,server}/`,
  `pkg/v1/{tlsid,client,server}/`.
- ADR 0016 (one-sibling/many-facades), ADR 0018 (portability, `x/sys` ban),
  ADR 0026 (resilience policies), ADR 0027 (metrics), ADR 0028 (config).
- Linux `include/asm-generic/socket.h` — `SO_REUSEPORT` = 15.
- `recvmmsg(2)`, `struct mmsghdr` — `<sys/socket.h>`.

## Amendment 2026-11-11 (#1331): the shards of a port 0 share the port drawn

`Shards(n)` binds n `SO_REUSEPORT` sockets on one address. An address asked as
`host:0` used to give each shard a port of its own on the goroutine engine's
streams — every bind of `:0` draws again —, so State's one row named the first
shard's port while the others listened on ports nobody knew, and its `Shards`
counted sockets that did not share an accept queue. Every engine that shards
now binds the first socket, reads the port the kernel drew, and binds the others
on that port, the host as asked (`withBoundPort`): the goroutine engine's
streams, the datagram groups (#977) and a loop group's per-loop listeners
(#856) alike. A later shard that cannot bind that port is the startup refusal
any shard's bind failure already was. Nothing changes for an address that names
its port, nor for which groups shard by default — that is #1330's, undecided.
`TestShards_portZeroIsOnePort` counts, in the kernel's own `/proc/net` tables,
N sockets on the one port State reports, on `127.0.0.1:0` and `[::1]:0`.

## Amendment 2026-11-12 (#1330): an address another process holds is refused, and shared only on request

D5 chose `SO_REUSEPORT` for accept throughput, and `Shards` defaults to one
listener per core where the platform has it. It never discussed what the option
admits besides our own shards: any other socket that sets it on the address —
on Linux under the same effective user — binds too, and the kernel splits the
connections. A second copy of a program, an old version not yet stopped, a
development server started twice: both started, both reported the address in
State, each served half the traffic, and nothing said so. `Shards(1)` restored
the "address in use" refusal and gave up the sharding.

The owner's decision of 2026-11-11 is the issue's first option with an explicit
opt-in:

- **A probe before the shards.** Before an address's sockets are opened with
  `SO_REUSEPORT`, the server binds it once plainly — no `SO_REUSEPORT`, the
  options the standard library gives a single listener — and closes it at once,
  on every engine that shards: the goroutine engine's streams, a loop group's
  per-loop listeners (#856) and a datagram group's `Shards` (#977). An address
  another socket holds fails `Start` with `AddressInUse` (`0.2.11.96`), its
  "address" field naming it. A bind the OS refuses with `EADDRINUSE` —
  `WSAEADDRINUSE` on Windows — is the same refusal, so `Shards(1)` and every
  single socket say it the same way; any other refusal stays `ListenFailed`.
  The probe of a stream address is a listen for the instant between its bind
  and its close, which the standard library does not separate; nobody else
  serves the address then, so a connection arriving in that instant is refused
  either way. An address asked with port 0 draws a port nobody holds and is not
  probed: #1331's one port is unchanged.
- **The window is left, and said.** Between the probe and the shards a process
  binding the address with `SO_REUSEPORT` can still join them. Closing it would
  take a bind that the kernel refuses to anyone after us, which `SO_REUSEPORT`
  is precisely not; the `Shards` doc names it.
- **What the probe guarantees depends on the platform's bind.** On Linux a
  plain bind conflicts with any listener on the port it overlaps, the wildcard
  address's included, so the probe refuses a second process whatever address it
  serves on. On the BSDs and darwin the bind sets `SO_REUSEADDR`, under which a
  listener on the wildcard address does not stop a bind on a precise one: the
  probe refuses an exact holder and, as a single listener's bind does, lets a
  precise address take its traffic from a wildcard one. It guarantees what a
  plain bind refuses, no more. Windows has no `SO_REUSEPORT` and never shards:
  its addresses are held with `SO_EXCLUSIVEADDRUSE` (ADR 0193), unchanged.
- **Sharing on purpose: `ShareAddress`.** A progressive restart starts the new
  process on the address the old one still serves, then drains the old one
  (ADR 0196 §D4, where Linux 5.14's `tcp_migrate_req` moves its queue to the
  group's other listeners). That needs the opposite of the default, said by the
  operator: the group option `ShareAddress` (`OptionShareAddress`, 31) binds
  every socket of the group's addresses with `SO_REUSEPORT` — a single listener
  included — and skips the probe; the kernel admits the other process only if it
  shares too. `ListenerStateValue.Shared` reports such a listener. Every engine
  honours it on an IP address where the platform has `SO_REUSEPORT`; a Unix
  socket's address is refused with `LoopOptionUnsupported`
  (`PacketOptionUnsupported` on a datagram group), and a platform without the
  option — Windows, Solaris, illumos — with `UnsupportedPlatform`, rather than
  dropped: a restart that cannot overlap must not believe it does.

The other two options were set aside: defaulting `Shards` to one gives up the
throughput D5 measured for every program to spare the ones started twice, and
keeping the default while saying it in State leaves the silent split in place.
`share_external_test.go` runs two processes on one loopback address: under the
default options — a stream group, `Shards(1)`, a datagram group's `Shards(2)` —
the second `Start` fails with `AddressInUse` naming the address; with
`ShareAddress` on both the second starts, State says `Shared`, and on Linux both
serve. `share_linux_internal_test.go` holds a port with a `SO_REUSEPORT` socket
and checks each engine refused, then joining with `ShareAddress`, and that a
free named port still gets its N shards.

## Amendment 2026-11-13 (#970): a bounded copy from a file still goes by sendfile

A copy into a connection whose group bounds writes went by the generic copy, a
bounded write per 32 KiB, so a file left through user space whenever
`WriteTimeout` was set. It now goes by the socket's own copy when its source
is one the kernel sends itself — a `syscall.Conn`, a file or a socket, alone or
under an `io.LimitedReader` —, one mebibyte under each write deadline: the
bound stays one per step, as it is one per write, never one for the whole copy.
Any other source, and a copy out of a connection whose group bounds reads, keeps
the generic copy. The Conn port's doc says so. The copy allocates a constant of
the call, not of its bytes, and that constant is not zero in Go 1.27: the
standard library's own `io.Copy` to a bare `*net.TCPConn` allocates 192 B in 4
allocations with the file's open, the engine's connection 80 to 170 B more
(`internal/service/net/server/BENCH.md`, edition 2026-11-13).

## Amendment 2026-11-15 (#970): a file's copy allocates nothing on a group with no bound

The amendment of 2026-11-13 said the copy's constant was not zero in Go 1.27. It is
not zero through `ReadFrom`: the socket's `ReadFrom` goes by `net.sendFile`, which
allocates four times a call. `io.Copy(c, f)` reaches the socket another way when the
destination is a `syscall.Conn`: `os.File.WriteTo` asks it for its RawConn and calls
sendfile on the socket's descriptor itself, with nothing allocated. A handler of a
group that bounds neither reads, nor the wait between them, nor writes, on a plaintext
socket under no layer — no TLS, no PROXY header, no close tracker —, now receives its
connection as such a `syscall.Conn`, the socket's RawConn asked once a connection and
kept: a 64 MiB file's copy allocates nothing (`TestConnRawView_fileCopyAllocs`, server
BENCH.md, edition 2026-11-15), and splice serves `io.Copy(f, c)` the same way. A
bounded or layered connection is handed out as before, and its copies keep their bound
per step through `ReadFrom` and `WriteTo`.

## Amendment 2026-12-01 (#1629): a sharded datagram group's reuseport choice is bounded to its shards

A `Shards(n)` datagram group asked for port 0 on Linux draws its port without
`SO_REUSEPORT` and sets the option once bound (#1585, #1601), so that its other
shards can join. From then on, for the group's whole life, the kernel admits
any later `SO_REUSEPORT` UDP socket of the same user on that port — a bind of
the port, or a draw of port 0 with the option, `udp_lib_lport_inuse` not
counting a same-user reuseport holder as a conflict —, and its hash hands that
socket about one flow in n + 1 while State still reports n healthy shards. A
named port is exposed the same way once its shards are bound: #1330 only said
the window between the probe and the shards.

The owner's decision is the issue's option (a): on Linux every address of a
datagram group with more than one socket of its own gets a classic BPF program
on its reuseport group (`SO_ATTACH_REUSEPORT_CBPF`) that only ever answers an
index below n. The kernel appends a socket that joins after the shards at an
index at or above n, and `run_bpf_filter` hands the datagram to
`reuse->socks[index]`, so that socket is never chosen; an index at or above the
group's size would fall back to the kernel's hash over every socket, the
joined one included, which is why the program ends in `mod n`.

- **The default spread is a keyed hash of the source.** The program reads the
  datagram's source address and port relative to the network header
  (`SKF_NET_OFF`: the skb's data starts past the UDP header there), branches
  on `SKF_AD_PROTOCOL` — IPv4 reads the port past the header's IHL, IPv6 mixes
  the four words of the address and reads the port at the fixed header's end,
  a dual-stack socket's IPv4 datagram taking the IPv4 branch —, multiplies by
  three odd keys drawn from `crypto/rand` at each attach, so nobody outside
  aims at a shard by choosing source ports, and ends in `mod n`. A flow stays
  on its shard. `SKF_AD_RXHASH` was set aside: it reads `skb->hash` as the
  driver left it, 0 on a card without RSS and with RPS off, which sends every
  datagram to shard 0. A load the packet cannot satisfy ends the program with
  0, an index below n too. `Steer`'s zero value, `SteerHash`, is that hash
  where the program is attached, and the kernel's 4-tuple hash elsewhere.
- **One program per group.** The kernel keeps one program per reuseport group,
  the last attached replacing the one before. `Steer(SteerCPU)`'s `cpu % n`
  already answers below n, so a SteerCPU group attaches it alone; any other
  group of several shards attaches the keyed hash. Never both.
- **Attached last, the readers started.** The program is attached once every
  shard of the address is bound, as SteerCPU's was: on a drawn port the
  kernel's group exists only once the second shard joined the first, and
  refuses a program before (EINVAL). Until then the kernel's hash spreads over
  the sockets in the group, the shards alone unless a socket joined in Start's
  window, so starting the readers first loses nothing.
- **Said in State.** The `reuseport-cbpf` row counts the groups that attach
  either program: on while one attached; refused by every one — EPERM under a
  seccomp filter, EINVAL before Linux 4.5 — it reads absent with the first
  refusal, and the group serves on the kernel's hash, unbounded.
  `KITSUNIUM_NET_DISABLE=reuseport-cbpf` attaches nothing and the row reads
  disabled.
- **Not with `ShareAddress`.** Sharing with another process is wanted there
  (ADR 0196 §D4): a `mod n` program would starve the other process's sockets,
  and its own program would replace ours. A ShareAddress group attaches no
  bounding program; `SteerCPU` with it is unchanged.
- **Detached before the shards close.** The program belongs to the kernel's
  reuseport group, freed only once no socket stays in it: a group closed with
  sockets that joined its port still in the kernel's group — a successor's
  under a progressive restart — left its `mod n` behind, and only n of the
  sockets left read anything (measured: 2 of 4 after a `Shards(2)` group's
  close; on main all four read). Close and Shutdown now detach the program
  (`SO_DETACH_REUSEPORT_BPF`, Linux 5.3) through one shard of each group that
  attached one, the bounding program or SteerCPU's, before closing the shards;
  `ENOENT` (no program), `ENOPROTOOPT` and `EINVAL` (a kernel before 5.3, which
  keeps the program) are ignored. The bound already does not hold once the
  first shard closes (limit 1), so detaching first takes nothing from it. A
  program another member attached in place of ours is detached too: the kernel
  keeps one per group.

What the program does not bound, written in the `Shards` and `Steer` docs.
First and most important, **a socket outside the kernel's group.**
`udp_reuseport_add_sock` puts a socket in the group only with the same family,
the same `bound_dev_if` and an equal address. A same-user `SO_REUSEPORT` socket
on the same port with a more precise address, the other family, or
`SO_BINDTODEVICE` forms a group of its own and wins the lookup — the exact slot
before the wildcard, `compute_score` preferring IPv4 over a dual-stack IPv6
socket, +4 for a device —, so the program is never asked and that socket reads
every datagram of its address or family (measured 64 of 64: a `udp :0` group
and a `udp4 0.0.0.0:P` socket; a `0.0.0.0` group and a `127.0.0.1` socket; the
same address with `SO_BINDTODEVICE lo`). The bound covers only sockets that
enter the kernel's group; detecting the others is #1677. Then, within the
group:

1. **A detached shard.** `reuseport_detach_sock` moves the group's last socket
   into the freed index, so a socket that joined after the shards may take the
   place of a closed one, Shutdown's shard-by-shard drain included. The bound
   holds while every shard of the group is open.
2. **Start's window.** A socket that joins between the first shard's bind and
   the last's takes an index among theirs, and a real shard then sits at an
   index at or above n, never chosen, and reads nothing; the same kind of
   window as #1330's.
3. **No program.** Off Linux, under `ShareAddress`,
   `KITSUNIUM_NET_DISABLE=reuseport-cbpf`, or a refused attach: such a socket
   takes its share.
4. **A connected socket.** A joined socket that connects to one peer marks the
   group as having connections, and the UDP lookup then scores the sockets
   past the program's choice: the connected one, matching the peer exactly,
   reads that peer's datagrams (measured on 6.12: 10 of 10).
5. **ICMP errors.** The error path (`__udp4_lib_err`, `__udp6_lib_err`) looks
   the socket up with no skb, which `reuseport_select_sock` answers with the
   kernel's hash: an ICMP error may be reported to the joined socket. No data
   reaches it this way.
6. **Broadcast and multicast.** `__udp4_lib_mcast_deliver` hands a copy to
   every matching socket, with no reuseport choice: a wildcard group receives
   broadcasts, and a joined socket gets its copy (measured: 64 to the joined
   socket, 128 over two shards).
7. **A replaced program.** `reuseport_attach_prog` replaces the group's program
   for any member: a joined socket may attach its own, and the bound falls
   silently while the `reuseport-cbpf` row still reads on.
8. **An aggregated row.** The row is on once any group of the server attached;
   one group's refusal does not show while another's program holds.

`shards_bound_linux_internal_test.go` joins a same-user `SO_REUSEPORT` socket to
a running group's drawn port — `Shards(2)` and `Shards(4)` on `127.0.0.77:0` and
`[::1]:0`, with the keyed hash and with SteerCPU — and sends one datagram from
each of 64 source sockets: the joined socket reads none and, with the keyed
hash, every shard reads some (before the change it read 29 of 64 on
`Shards(2)`). Under `ShareAddress` and under the switch it reads its share and
no program is attached; a refused attach leaves the row absent and the group
serving. `TestShards_closedGroupLeavesNoProgram` joins four sockets to a
bounded `Shards(2)` group's port and closes the group, by Close and by
Shutdown: all four then read (2 of 4 before the detach). `Test_boundHashProgram` runs the program on hand-built IPv4 (with an
option word) and IPv6 datagrams: every answer below n, one shard per flow, 256
flows over four shards, 0 on a packet cut short.
`TestReuseport_loopbackSeparatesGroups` measures the kernel's grouping, so it
runs under the switch.
