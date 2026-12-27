# Public network contracts for external providers

[MIG-S05](https://github.com/kitsunium/sdk/issues/1688) prepares
[stream and datagram providers](https://github.com/kitsunium/framework/issues/9),
[HTTP providers](https://github.com/kitsunium/framework/issues/10) and the
[peer transport](https://github.com/kitsunium/framework/issues/26). The
consumer chooses the provider and owns the interface. All SDK paths below
are under `github.com/kitsunium/sdk/pkg/v1/net`.

## Listening and stopping

The example in `testdata/transport_test.go` defines a small `endpoint`
interface. Both adapters share startup, address discovery, graceful shutdown
and immediate close. Their callbacks deliberately differ.

| Capability | SDK API | Consumer responsibility |
| --- | --- | --- |
| TCP stream | `(*server.Server).TCP`, `server.Conn`, `server.HandlerFunc` | Frame the message and handle partial reads and writes. The example uses a four-byte frame. |
| UDP message | `(*server.Server).UDP`, `server.Packet`, `server.PacketHandlerFunc` | Preserve datagram boundaries and copy borrowed input before retaining it. Reply while the socket is live. |
| Stream engine | `server.Engine`, `server.EngineGoroutine`, `HandleLoop` | Choose a compatible handler. Inspect the selected backend and degradation in `State()`. Keep the engine's rings, threads and scheduling inside the SDK. |
| HTTP | `http1`, `http2`, `net/http` handlers and server group options | Choose protocol versions, TLS policy, middleware order and routes. The protocol packages own framing and flow control. |
| Long-lived HTTP and assets | `sse`, `websocket`, `static` | Choose which endpoints to expose, their authorization, event sources and files. |
| Outbound HTTP | `client` and `tlsid.Identity` | Supply destination, cancellation, credentials and product retry policy per instance. |
| Peer links | `server.Admission`, `tlsid.PeerCredentials`, `tlsid.Verify` | Set budgets, constrain peer identity and decide membership. No consensus or cluster state is required to bind a socket. |

Construct one `server.New(server.WithoutEnvironment())` per isolated instance.
The option ignores `KITSUNIUM_NET_ENGINE` and `KITSUNIUM_NET_DISABLE` on
that instance. Plain `New()` retains the operator settings. The SDK rejects
incompatible options with matchable errors such as `EngineUnsupported`
or `PacketOptionUnsupported`. An unsupported engine and a degraded
capability have distinct outcomes.

1. Declare named groups and start the endpoint. A context cancelled before
   binding returns its error and the instance may be retried. On a bind
   failure, earlier sockets are closed. Build a fresh instance for the next
   attempt and use `errors.Is(err, server.AddressInUse)` for a collision.
2. After `Start(ctx)` succeeds, `BoundAddresses(group)` returns a copy in
   listener order, including ports selected by the kernel for `:0`.
   It returns no addresses for an unknown group, an incomplete start or a
   draining or stopped instance. The caller owns the running server after
   startup. Use `Serve(ctx)` for cancellation-driven shutdown.
3. `Shutdown(ctx)` withdraws readiness, allows the configured grace and
   signals raw handlers through `server.DrainSignal(ctx)` on their handler
   context. TCP handlers can finish their response. Packet callbacks must
   return promptly as the socket may close during handover. Select on
   `ctx.Done()` too. A handler stuck outside the socket can outlive
   shutdown. The caller gets `server.DrainTimeout` if work remains when
   the budget expires. `Close()` cuts connections immediately.

## Peer transport boundary

The current consensus TCP and PEM implementations use two private network
packages. The following public names let their destination use the same
implementation without importing SDK internals.

| Current use | Public operation |
| --- | --- |
| Limit outstanding handshakes by remote address | `server.NewAdmission(server.AdmissionConfig{…})`, `Admit`, `SetReserved`, `Refused` and `server.PreHandshake` |
| Build a peer identity or reload it from disk | `tlsid.NewPeerCredentials` or `tlsid.LoadReloadable(tlsid.FilesConfig{…})` |
| Validate each peer and obtain its certificate identity | `ClientConfig` and `ServerConfig` with `tlsid.Verify` over `tlsid.PeerIdentity`, then `tlsid.PeerOf` on the completed, verified handshake |

Keep the ordinary `tlsid.Identity` for HTTP. A peer transport holds a private
pointer to reloadable credentials. `Certificate()` includes the private key.
Keep returned certificates and root pools immutable and never log them.
The peer client verifies the chain and usage against explicit roots. Its
verification callback must check the expected peer identity, including any
cluster, slot and pin constraints. `PeerOf` alone cannot authenticate a peer.

The framework owns profile resolution and the decision to activate
middleware, replication or a particular provider. Existing SDK policies and
consensus consumers remain in place pending their destination checks.

## Reproduction

From the repository root run `node docs/migration/network/run.mjs`.
The runner creates a separate Go module, disables workspace and proxy
resolution, uses local replacements for this revision and rejects any
skipped or missing test. Its dependency check excludes application and
framework packages. Published versions require a separate check without
replacements.

The HTTP/2 tests cover two different owners of the close.

- [#1623](https://github.com/kitsunium/sdk/issues/1623) checks a worker
  completing outside its batch while the server drains. The adapter sends
  one GOAWAY, finishes the response and leaves the close to the engine.
- [#1624](https://github.com/kitsunium/sdk/issues/1624) checks an explicit
  response close or pressure while the server stays live. A clean native
  close half-closes after flushing and discards late input until EOF or the
  fixed linger deadline. A silent peer cannot extend that deadline.

```sh
go test -count=1 -p=1 -parallel=1 -run '^Test(LoopHandler_(oneGoAwayAConnectionThroughTheDrain|pressureClose)|LoopHTTP2_(drainLateReader|closeLateReader)|GracefulClose_withoutDrain)$' ./internal/service/net/http2 ./internal/service/net/loop ./internal/service/net/server
```

## Cost of a first exchange

On Linux amd64, Go 1.27.5, CGO disabled and one Go worker, the S02 TCP
and HTTP clients ran against the S04 tree and the S05 working tree on the
same host. Each median covers nine new processes, after a separate init
trace. The clients used local module replacements. These are first-command
costs including shutdown. The complete seven-client transfer gate remains
separate.

| Client | SDK at S04 | S05 | S04 limit |
| --- | ---: | ---: | ---: |
| TCP process time, µs | 4,812 | 5,000 | 5,763 |
| TCP allocations | 125 | 129 | 132 |
| TCP allocated bytes | 91,048 | 91,432 | 95,601 |
| TCP executable bytes | 10,660,625 | 10,672,365 | 10,873,838 |
| HTTP process time, µs | 5,481 | 5,531 | 6,159 |
| HTTP allocations | 347 | 352 | 365 |
| HTTP allocated bytes | 177,472 | 178,096 | 186,346 |
| HTTP executable bytes | 11,341,354 | 11,352,198 | 11,568,182 |

S05 first measured 133 TCP allocations. Waiting on the immutable reader
signals directly and avoiding a ticker when all streams have finished
saved four allocations. Both clients have one goroutine at entry, unchanged
output, files, dependencies and SDK initializers compared with S04.

S02 recorded 28 SDK packages. S04 and S05 both have 29. The full path delta
is the split of `internal/core/app/health` (S01 owner F06, removal S15)
into `internal/core/probe` and `internal/service/probe` under ADR 0267.
One defines the registry port and values, the other owns the shared
registration logic. Neither adds an SDK initializer. Keep this explicit
difference for review at the destination gate. The original package-count
limit remains 28.
