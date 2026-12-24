<!-- updated: 2026-10-05T00:00:00Z -->
# internal/core/

The long rows of the Contents table moved, unchanged and under the same section title, to
`internal/core/NOTES.md` (ADR 0253): read it before editing a package whose row is not below.

## Purpose

Domain **interfaces** and immutable domain **value types** for the SDK's domains — one row each in the table below, from **codecs, the logger, log-transport writers, cryptographic schemes, byte transforms, OS process supervision, and identifier generation** (ADR 0012, ADR 0013, ADR 0014, ADR 0016, ADR 0024) to every domain a later ADR admitted. Core describes "what the SDK's domains are" without prescribing how they are realised — every method body belongs in `internal/service/*`, every public alias belongs in `pkg/v1/*`. Plug-in registries (codec, writer, crypto, transform, id, and the metrics exporter, trace exporter and view engine registries) are the deliberate exception: they carry routing state, no domain logic. `proc` is the deliberate counter-example — no registry: each primitive has a single canonical OS implementation chosen at build time by platform tag. `token` is the second counter-example, and its reason is stronger: a token registry's key would be the `alg` header, which the attacker writes (ADR 0042). `statemachine` (ADR 0120) is a sibling whose two ports the CALLER implements — the store of the entities a machine drives and the journal of its records — so its contract is ports and the values they speak, and the engine is `internal/service/app/statemachine`.

## Contents

Packages are grouped by FAMILY, the same families in every layer (ADR 0155
§2): a domain lives at `<family>/<domain>`. Where a family holds several
domains, its directory holds no Go code — it is a prefix, not a package — and
carries a `CLAUDE.md` naming its members and the rule that put them together:
`security/` (`authz`, `oidc`, `redact`, `secret`, `session`, `token`), `observe/` (`logger`
with `logger/level` and `logger/writer` beneath it, and beneath those the
code mirrors of the logger engine's `middleware/*`, `sink/*` and
`writer/{journald, nettransport, otlpjson, rotfile}`, `metrics`, `otel`, `profiling`,
`trace`), `data/` (`cache`, `codec` with `codec/scratch` and one code
package per codec beneath it, `docstore`, `queue`, `sql`, `stream`, `transform`, `vfs`)
and `app/` (`cli`, `config`, `events`, `forward`,
`health`, `i18n`, `id`, `lifecycle`, `lock`, `mail` with `mail/spool` beneath
it, `resilience`, `scheduler`, `statemachine`, `validation`, `view`). Where the family's core is
one package, that package sits at the family's path (`crypto/`, `net/`,
`proc/`), and a service package beneath it with codes, values or ports of its
own is mirrored beneath it at the same path (`crypto/key/jwk`, `proc/ipc` —
ADR 0160). No domain sits at the root of this layer any more, and the root
`CLAUDE.md` architecture tree names every package by its path
(`check-domain-docs.sh`).

| Package | Purpose | Code range (ADR 0005/0006/0012/0013) |
|---|---|---|
| `data/codec/` | `Codec` / `StreamingCodec` / `BoundedStreamingCodec` / `Sniffer` / `Encoder` / `Decoder` / `Appender` + process-wide registry, `Format` value type | `0.2.2.*` |
| `data/codec/<format>/` | the codes and `errs.Define` sentinels of `internal/service/data/codec/<format>` — twenty packages, one per codec plus `strictjson`, `jsonpatch`, `jcs` and `jsonschema`, codes and nothing else (ADR 0160 §2) | each its service range, `0.3.<PP>.*` |
| `observe/logger/writer/` | `Factory` / `Name` / `Config` + process-wide registry mapping a writer name to a `Sink`-producing factory (ADR 0012); beneath `observe/logger/` because what it produces is the logger's `Sink` | `0.2.3.*` |
| `crypto/` | eight registries on one `Algorithm` keyspace: `AEAD` + redacting `Key` (`Seal`/`Open`), the non-authenticated `Hasher` (`Sum`/`SumHex`/`NewHash`), the `Signer` (`Sign`/`Verify`/`GenerateKey`), the key-separation `Deriver` (`Subkey`), the password-storage `PasswordHasher` (`HashPassword`/`VerifyPassword`/`NeedsRehash`), the detached `MAC` (`MACTag`/`MACVerify`), the `Agreement` DH port, and the chunked `StreamSealer` (ADR 0013 + ADR 0014) | `0.2.4.*` |
| `crypto/key/jwk/` | the JSON Web Key format's codes and sentinels and nothing else — the format itself is `internal/service/crypto/key/jwk`, at the mirrored path (ADR 0160); `crypto/key/` holds no Go code | `0.3.42.*` (allocated to the service, value unchanged) |
| `data/transform/` | `Compressor` port + process-wide registry mapping an `Algorithm` to a `Compressor` (`Compress`/`Decompress`); a parallel registry, never a codec `Format` (ADR 0014); the optional `BoundedDecompressor` and, since ADR 0213, `StreamingCompressor` (`NewReader(r, max)` / `NewWriter(w)`); since ADR 0160 also the stdlib schemes' sentinels | `0.2.5.*`; `0.3.26.*` |
| `observe/logger/` | `Logger` / `Handler` / `Sink` / `Encoder` interfaces, `RecordEvent` (incl. `TraceContext`), `AttrValue`, `Value`, `Kind`, `TraceContextValue` + the `TraceContextSource` FUNC port (ADR 0062 — stdlib-only: the trace domain is NOT imported here); since ADR 0160 also the logger engine's codes and sentinels (`WriterNil` … `WriteFailed`) | `0.2.1.*` (reserved, empty) + `0.3.1.*` (the engine's) |
| `observe/logger/{middleware/{async, encwrite, failover, multi, recover, route, sample, tee}, sink/{console, file, syslog}, writer/{journald, nettransport, otlpjson, rotfile}}/` | the codes and sentinels of the logger engine's decorators, terminals and writers — one core package per engine package that declares a code, and nothing else in it (ADR 0160 §2) | `0.3.13.*`–`0.3.21.*`, `0.3.27.*`–`0.3.31.*` (the engines') |
| `app/mail/` | electronic-mail port: `Transport` frozen at one method, `BatchSender`/`Outbox` siblings, the message as a value (`MessageValue`/`AddressValue`/`AttachmentValue`/`HeaderFieldValue`), `EnvelopeValue` where Bcc becomes RCPT TO and no header, the header names the composer owns, and every refusal — CR/LF/NUL in a header is a typed refusal, never a repair. The guards themselves (the injection gate, the addr-spec subset, `Validate`, `Envelope`) are the service's since ADR 0160; **no registry** (ADR 0064) | `0.2.31.*` + the engine's `0.3.61.*` (ADR 0160) |
| `observe/logger/level/` | `Level int8` + `Debug`/`Info`/`Warn`/`Error` constants + `String()` | `0.2.17.*` |
| `proc/` | OS process-supervision foundation: `Process` / `Reaper` / `Group` / `Listener` ports + `Spec` / `ExitValue` / `LimitValue` / `NotificationValue` / `Signal` / `Resource` value types; no registry (build-tag selection) (ADR 0016) | `0.2.6.*` |
| `proc/ipc/` | the private socket's contract: the `Listener` port (frozen at five — `Accept`/`Addr`/`Close`/`Path`/`Refused`) and the `Dialer` port (frozen at one), `PeerValue` (the kernel's word on the peer, `Verified` false where only the directory admitted it) and `Conn`; the engine is `internal/service/proc/ipc`, and its `Config` stays there (ADR 0074, ADR 0148, ADR 0160) | `0.3.91.*` (allocated to the service, value unchanged) |
| `proc/ipc/rpc/` | a call over the private socket's contract (ADR 0218): the `Caller` port (frozen at four — `Call`/`Stream`/`Ping`/`Close`), the `Handler` and `Router` ports (each frozen at one), `Request` (`Method`, `Peer`, `Decode`, `Send`) and `Stream` (`Recv`, `Close`) | `0.3.106.*` |
| `proc/service/` | a service unit's contract (ADR 0214): systemd.service(5)'s directives as typed values (`Type`, `Restart`, `KillMode`, …, a zero being the directive's default), `State`/`Sub`/`Result`, `StateValue`/`EventValue`, `CommandValue` and `ParseCommand` (the prefixes `@-:+!\|`), and the ports `Spawner`, `Attacher`, `CgroupKill`, `NotifySource` and `Clock` (the kernel's `clock.Timed`); the engine is `internal/service/proc/service` | `0.3.105.*` (allocated to the service) |
| `id/` | `Generator` port + `Scheme` registry (UUIDv4/v7, ULID, snowflake, NanoID, KSUID; TypeID is constructor-only — it needs a prefix, so nothing is registered under it); canonical-string output (ADR 0024) | `0.2.7.*` + the engine's `0.3.39.*` (ADR 0160) |
| `app/i18n/` | message-translation port: `Catalog` frozen at two methods with `KeyLister`/`Fallbacker` as ADR 0039 siblings, `TagValue` (BCP 47 subset), `MessageValue` (compiled at load), CLDR `Form` (`FormOther` is the zero), `CountValue` (the CLDR operands, carrying the DISPLAY precision) and `Args map[string]string`; **no registry** (ADR 0063) | `0.2.30.*` + the engine's `0.3.60.*` (ADR 0160) |
| `app/resilience/` | `Runner` port + 7 concrete policies (retry/circuit-breaker/rate-limit/bulkhead/timeout/fallback/hedging), and the `RetryBudget` sibling port retry and hedging share (ADR 0039, #475); **no registry** (ADR 0026) | `0.2.8.*` |
| `observe/profiling/` | the profiling domain's values — a decoded profile, a fold onto owners, a goroutine alone or grouped — and its codes; **no port**: one engine, the runtime's, and the attribution a fold applies is a function the caller passes (ADR 0121, given this core by ADR 0160 §1) | `0.3.89.*` (the engine's) |
| `observe/otel/` | the OpenTelemetry types every signal shares — the typed `AttrValue` (`common.proto` `KeyValue`/`AnyValue`), `ResourceValue` (+ `ServiceNameKey`/`UnknownService`) and `ScopeValue` — with `observe/metrics/` and `observe/trace/` both above it, so neither signal borrows the other's model (the extraction ADR 0051 §Decision 2 named). It owns NO code: `ValidateAttrs` / `SortAttrs` / `NormalizeResource` panic with the sentinel their CALLER passes, and `NormalizeScope` takes the signal's own default name | none |
| `app/config/` | `Source` / `Validator` / `Watcher` ports; env+file loader + cross-OS poll watcher in service (ADR 0028 + ADR 0061) | `0.2.10.*` |
| `net/` | network domain contract: TLS identity (opaque, redacting), listener/handler ports, outbound `Policy`, the Server-Sent Events frame as a value (`SSEEventValue` + `Validate`), the WebSocket protocol's vocabulary (`WSOpCode` / `WSCloseCode` with `Sendable`/`Echoable` / `WSMessageValue` and the handshake constants — RFC 6455, ADR 0047) and the drain signal a long-lived handler observes; the wire formats themselves are `service/net/{websocket,sse}`'s (ADR 0160 §4); **no registry** (ADR 0029) | `0.2.11.*` |
| `net/http2/` | the HTTP/2 codec's values and sentinels, ADR 0221: `FrameValue`, `LimitsValue` — ADR 0195 §D3's bounds, with `Resolve` —, the frame types and flags, `ErrCode`, `SettingValue`; the frame layer and HPACK are `service/net/http2`'s | `0.3.109.*` |
| `app/scheduler/` | time-driven execution contract: `Job` + `Schedule` (both FUNC ports) + `Scheduler`, `EntryValue` / `ResultValue`; **no registry** (ADR 0041) | `0.2.12.*` + the engine's `0.3.43.*` (ADR 0160) |
| `app/lifecycle/` | ordered start/stop contract: `Start` + `Stop` (both FUNC ports) + the three-method `Lifecycle`, `ComponentValue` / `TransitionValue` / the two-valued `Phase`; the Add order IS the dependency order and shutdown is its exact reverse, with **no graph** — a linear sequence already is a topological order (ADR 0050 §D1); a `Stop` is called only for a component whose `Start` returned nil, which is what lets a teardown assume its own construction succeeded; **no registry** (ADR 0050) | `0.2.19.*` + the engine's `0.3.49.*` (ADR 0160) |
| `security/token/` | security-token contract: one-method `Issuer` / `Verifier` ports, their allocation-free sibling `VerifierInto` (the SDK's only port not safe for concurrent use through one `VerifyScratch`; ADR 0186 §D9) with the caller-owned fixed-capacity `ClaimsBuf`, the redacting immutable `ClaimsValue`, and a closed `Algorithm` enum in which `none` has no representation; **no registry**, because its key would be the attacker-written `alg` header (ADR 0042) | `0.2.13.*`; `0.3.44.*` (the formats' refusals, ADR 0160) |
| `validation/` | value-checking contract: the `Constraint[T]` FUNC port, the located `ViolationValue`, the `ReportValue` that collects them (its zero value passes, and it is deliberately NOT an `error`), and the path grammar `RootPath`/`JoinField`/`JoinIndex`; **no registry** (ADR 0046) | `0.2.15.*` + the engine's `0.3.47.*` (ADR 0160) |
| `security/authz/` | authorization contract: the `Policy` and `Condition` FUNC ports, the three-valued `Decision` (`Abstain` is the ZERO value), the immutable `RequestValue` and the typed `AttrValue`; **no registry** — a registry's key would be a policy name, and there is no such vocabulary that is not the caller's (ADR 0057) | `0.2.26.*`; `0.3.56.*` (the engine's construction refusals, ADR 0160) |
| `app/health/` | liveness / readiness / startup contract: `Check` (context-carrying) and `SelfCheck` (deliberately context-FREE, so a liveness check cannot reach a dependency), `Probe`, `Status`, `ResultValue`; **no registry** (ADR 0060) | `0.2.29.*` + the engine's `0.3.59.*` (ADR 0160) |
| `events/` | in-process event bus contract: the `Listener` FUNC port, the frozen three-method `Bus`, `SubscriptionValue` / `DispatchValue` / `Priority`, and the `Halt` control sentinel; keyed on the event's concrete Go TYPE (`EventType = reflect.Type`), so an interface type is refused at registration rather than listed and never called; **no registry**. **`events` is not `queue`** — in-process, synchronous, same-goroutine, no durability and no retry; the frontier table lives in its `CLAUDE.md` (ADR 0053) | `0.2.22.*` + the engine's `0.3.52.*` (ADR 0160) |
| `app/mail/spool/` | the durable mail outbox's codes and sentinels, and nothing else: the spool is one engine over `app/mail.Transport` and `data/queue`, with no port of its own; its values stay the service's (ADR 0111, ADR 0141, ADR 0160) | `0.3.81.*` (ADR 0160) |
| `app/forward/` | store and forward's codes and sentinels, and nothing else: the forwarder is one engine over `data/queue` and `app/resilience`, its `Sender` a function of the service's (ADR 0185, ADR 0160) | `0.3.93.*` (ADR 0185) |
| `security/oidc/` | the relying party's values: `ClientAuth`, `EndpointsValue`, `TokensValue` (every token a `secret.Value`), and the refusals of a sign-in; **no port** (ADR 0270) | `0.2.39.*` |
| `security/session/` | server-side session contract: a `Store` port FROZEN at five methods with `Sweeper` as its first type-asserted sibling, the `Sealer` that renders an identifier as a cookie value, the opaque redacting `ID`, and the immutable `SessionValue`; **no registry**. `Regenerate` is the only call that binds a subject and always rotates the identifier, so session fixation is prevented by absence rather than by a step (ADR 0045) | `0.2.14.*`; `0.3.46.*` (the stores' and the sealer's refusals, ADR 0160) |
| `security/redact/` | display-redaction contract: the `Redactor` port FROZEN at five methods (`Name`/`Text`/`JSON`/`Value`/`Attrs`), the `DocumentValue` a JSON rendering returns, and the values every implementation writes and a caller compares against — `Placeholder`, `Ellipsis`, `MinBytes`, `Unencodable`; **no registry** — one engine, whose `Config` is its own (ADR 0074). Created by ADR 0160 for the domain ADR 0101 shipped as an engine alone; `Attrs` takes `observe/logger/`'s `AttrValue` (a lateral import) | `0.3.73.*` (ADR 0160) |

The distribution domains — `entitlement`, `selfupdate`, `gate` and `vcs` (now
`git`) — left this layer for the framework (ADR 0158): their contracts are
`framework/internal/core/<domain>`, and their ranges `0.2.33.*`–`0.2.36.*` kept
their values there (ADR 0160).

`Major=0` (internal), `Layer=2` (core) for a range the core allocated; a `Layer=3` range in the last column was allocated to the service package at the same path, which raises it, and is declared here since ADR 0160 §2 — `LL` records the layer that allocated a range, not the one that declares it, so its value never changed (ADR 0160 §3). Each package owns the slots in the last column of the table; `docs/error-codes.yaml` lists every code they declare. `observe/logger/` is the one package whose own core slot (`0.2.1.*`) is reserved and holds no code. `scripts/pre-commit/check-core-symmetry.sh` holds this layer to the service's: every service domain has its core here at the same path, and a package here declaring a code either sits at an engine's path — the engine whose range it declares, or the directory of the engines a family's core serves (`crypto`, `net`, `proc`, `data/codec`, `observe/logger/writer`) — or, beneath a domain, owns only ranges this layer allocated (`observe/logger/level`, `0.2.17.*`).

## Module

A directory of the `github.com/kitsunium/sdk/internal` module (ADR 0171), whose `go.mod` is at `internal/`; it was a module of its own until ADR 0162, then a directory of the root module. `cd internal/core && GOWORK=off go build ./...` builds this layer's packages.

## Conventions

- **Interface-first.** Core packages expose interfaces + immutable value structs. Any method with a non-trivial body belongs in `internal/service/*`.
- **Every port is generated.** Every exported interface of this layer — 143 in 34 packages, 339 methods, counted over the `gen_ports.go` files — is declared under `ports:` in its domain's design file and written by `kit gen` into its package's `gen_ports.go`, with its doc comment; it is edited in the design, never in Go, then `kit gen` and `make api` (ADR 0163). `lock`'s three were the first, every other one followed, content moved: a file the move left with nothing but its package comment is gone (rule 5), and every package comment is now one file's, `doc.go`, which kit writes from the design (ADR 0167) — `lock.go`, `cache.go`, `counter.go` and every other file that held it alone went the same way. A new interface here is a port: declare it in the design first. Everything else exported here — values, func ports, codes, sentinels — stays hand-written, held to the design by the pins (`gen_api*_test.go`).
- **Role-suffix on exported structs** (ktn-linter `KTN-STRUCT-ROLE`): `AttrValue`, `RecordEvent`, `Value`. Short aliases (`Attr = AttrValue`) re-exported at `pkg/v1/observe/logger`.
- **Imports allowed**: stdlib + `internal/kernel/*` + **other `internal/core/*` packages**. Never `internal/service/*`, never `pkg/*`, never `third-party/`. A lateral import is not a violation: `scripts/check-layer-deps.sh`'s core query names what is above core and says nothing about siblings, and `core/observe/metrics` and `core/observe/trace` both build on `core/observe/otel`'s shared model by decision (ADR 0051 §2). This line used to omit the sibling case, the gap `internal/CLAUDE.md` records for the service row.
- **Plug-in registries** (codec, writer, crypto, transform, id, view, and the metrics and trace exporters): constructors carry `// IFACE-PLUGIN:` markers — concrete types stay unexported; the registry hands instances back behind the domain interface (`Codec`, `Factory`, …). Each is an instance of `kernel/plugin.Registry` (ADR 0159) and keeps only its domain's refusal — its code, its reason, the fields naming the key.

## Do NOT

- Add concrete runtime types with stateful methods here. The `codec` / `writer` / `crypto` / `transform` / `id` / `metrics` / `trace` / `view` registries' `snapshot.Value`-backed lookups are the deliberate exceptions — they carry no domain logic, only routing.
- Import `context` outside of interface signatures — **except for a single-method function port**, i.e. a named `func(ctx context.Context) …` type that IS the contract (`resilience.Operation`, ADR 0026). Such a type is a declaration, not plumbing: it is the function-shaped equivalent of a one-method interface, and the Go stdlib uses the same shape (`http.HandlerFunc`). Forcing it into an interface would make every call site write an adapter for no gain. This exception does NOT admit `context` in struct fields, value types, or package-level state.
- Reach upward into `internal/service/*` or `pkg/*`.
- Grow a **new** sibling without first widening the layer's purpose statement (the `writer` sibling was admitted by ADR 0012; `crypto` by ADR 0013; `transform` by ADR 0014; `proc` by ADR 0016; `id` by ADR 0024, which opens the Phase-B new-domain wave — observability/reliability/configuration land in ADR 0025–0028; `net` by ADR 0029; `scheduler` by ADR 0041; `token` by ADR 0042; `session` by ADR 0045; `validation` by ADR 0046, which also records how it FEEDS `config.Validator` instead of replacing it; `cache` by ADR 0049, which adds a domain ABOVE the ADR 0025 kernel primitive rather than moving it; `lifecycle` by ADR 0050, which assembles the pieces the other domains already ship rather than adding a new capability; `trace` by ADR 0051, which completes observability's third pillar and REUSES this layer's attribute model rather than twinning it; `lock` by ADR 0052; `events` by ADR 0053, which admits an IN-PROCESS bus and draws the line to the `queue` domain that follows before either can drift into the other).

## Verification

```
# Primary (Bazel)
bazel test --config=race //internal/core/...

# Fallback (go test)
cd internal/core && GOWORK=off go test -race -cover ./...
# expected: codec ~100% (registry + format), logger has interface-only files +
# value/kind tests, logger/level 100%.
```

## Subtree

- `data/codec/` — see `internal/core/data/codec/CLAUDE.md`
- `observe/logger/writer/` — see `internal/core/observe/logger/writer/CLAUDE.md`
- `crypto/` — see `internal/core/crypto/CLAUDE.md`
- `crypto/key/jwk/` — see `internal/core/crypto/key/jwk/CLAUDE.md` (the JWK format's codes, declared at the path that mirrors the service — ADR 0160)
- `data/transform/` — see `internal/core/data/transform/CLAUDE.md`
- `proc/` — see `internal/core/proc/CLAUDE.md` (OS process-supervision foundation, ADR 0016)
- `proc/ipc/` — see `internal/core/proc/ipc/CLAUDE.md` (the private socket's ports and values, and why the configuration is not among them — ADR 0160)
- `proc/ipc/rpc/` — see `internal/core/proc/ipc/rpc/CLAUDE.md` (the ports of a call over the private socket and the `0.3.106.*` codes — ADR 0218)
- `proc/service/` — see `internal/core/proc/service/CLAUDE.md` (a service unit's directives, states and ports — ADR 0214)
- `data/stream/` — see `internal/core/data/stream/CLAUDE.md` (the frozen Stream, the reader's own offset, and the frontier with `queue` — ADR 0231)
- `data/queue/` — see `internal/core/data/queue/CLAUDE.md` (the frozen Broker, at-least-once in the type, and why the routing key is a name — ADR 0054; the siblings and the mark ADR 0151 added)
- `id/` — see `internal/core/id/CLAUDE.md` (identifier generation, ADR 0024)
- `app/i18n/` — see `internal/core/app/i18n/CLAUDE.md` (the frozen Catalog, the CLDR Form, and why the plural rules follow the message — ADR 0063)
- `app/resilience/` — see `internal/core/app/resilience/CLAUDE.md` (reliability policies, ADR 0026)
- `observe/metrics/` — see `internal/core/observe/metrics/CLAUDE.md` (observability, ADR 0027 / ADR 0044)
- `observe/otel/` — see `internal/core/observe/otel/CLAUDE.md` (the model both signals share, and why the refusal is the caller's — ADR 0051 §Decision 2)
- `app/config/` — see `internal/core/app/config/CLAUDE.md` (configuration + schema, ADR 0028 + ADR 0061)
- `net/` — see `internal/core/net/CLAUDE.md` (network domain, ADR 0029)
- `app/scheduler/` — see `internal/core/app/scheduler/CLAUDE.md` (time-driven execution, ADR 0041)
- `app/lifecycle/` — see `internal/core/app/lifecycle/CLAUDE.md` (ordered start/stop, ADR 0050 — and why there is deliberately no dependency graph and no autowiring)
- `observe/` — see `internal/core/observe/CLAUDE.md` (the observe family: its members, the rule that put them together, and why the writer registry sits beneath the logger)
- `security/` — see `internal/core/security/CLAUDE.md` (the security family: its members, the rule that put them together, and why a scheme they call stays in `crypto/`)
- `data/` — see `internal/core/data/CLAUDE.md` (the data family: its members, the rule that put them together, and why `docstore` gained its contract here only with ADR 0160)
- `app/` — see `internal/core/app/CLAUDE.md` (the app family: its members, the rule that put them together, and why the in-process `events` bus is here while the durable `queue` is `data`'s)
- `security/token/` — see `internal/core/security/token/CLAUDE.md` (security tokens, ADR 0042)
- `validation/` — see `internal/core/validation/CLAUDE.md` (value validation, ADR 0046)
- `data/vfs/` — see `internal/core/data/vfs/CLAUDE.md` (the filesystem port, ADR 0056 — and why reading is an alias rather than a new interface)
- `app/view/` — see `internal/core/app/view/CLAUDE.md` (server-side rendering, ADR 0058 — the contract built ON html/template, the one trust type, and the XSS the SDK cannot see)
- `lock/` — see `internal/core/lock/CLAUDE.md` (mutual exclusion, ADR 0052 — ownership, renewal and fencing decided out loud, and the guarantee the domain does NOT make)
- `data/cache/` — see `internal/core/data/cache/CLAUDE.md` (the cache domain, ADR 0049 — and why it is NOT `internal/kernel/collections/cache`, which stays exactly what ADR 0025 made it)
- `app/cli/` — see `internal/core/app/cli/CLAUDE.md` (the FUNC ports, leaf-XOR-group, and why nothing can exit — ADR 0065)
- `security/authz/` — see `internal/core/security/authz/CLAUDE.md` (the two FUNC ports, why abstention is the zero value — ADR 0057)
- `security/redact/` — see `internal/core/security/redact/CLAUDE.md` (the frozen `Redactor` port, the values every implementation writes, and why the engine's configuration is not here — ADR 0101, ADR 0160)
- `observe/trace/` — see `internal/core/observe/trace/CLAUDE.md` (distributed tracing, ADR 0051 — the W3C refusals, and why the attribute model is `core/observe/otel`'s)
- `app/statemachine/` — see `internal/core/app/statemachine/CLAUDE.md` (the two ports the caller implements, why absence is an answer, and why a trigger is stored as a number — ADR 0120)
- `security/secret/` — see `internal/core/security/secret/CLAUDE.md` (the redacting value, the frozen versioned port, and why the bytes sit behind a pointer — ADR 0096; the subject-key port and why a subject is lowercase — ADR 0142)
- `security/oidc/` — see `internal/core/security/oidc/CLAUDE.md` (the OpenID Connect client's values and refusals, ADR 0270)
- `security/session/` — see `internal/core/security/session/CLAUDE.md` (server-side sessions, ADR 0045 — and the frontier table that keeps this domain from becoming an authentication framework)
- `data/sql/` — see `internal/core/data/sql/CLAUDE.md` (the four ports and their siblings, why they speak the stdlib's own types, and the closed dialect set — ADR 0055, ADR 0139)
- `events/` — see `internal/core/events/CLAUDE.md` (in-process event bus, ADR 0053 — and the `events` / `queue` frontier table, which is the first thing to read there)
- `observe/logger/` — see `internal/core/observe/logger/CLAUDE.md` (the human-readable surface doc is the facade's generated `pkg/v1/observe/logger/README.md`)
- `app/mail/` — see `internal/core/app/mail/CLAUDE.md` (the frozen Transport, Bcc in the envelope, and the injection gate — ADR 0064)
- `app/mail/spool/` — see `internal/core/app/mail/spool/CLAUDE.md` (the durable outbox's codes and sentinels, declared here since ADR 0160)
- `app/forward/` — see `internal/core/app/forward/CLAUDE.md` (store and forward's codes and sentinels, ADR 0185)
- `observe/logger/level/` — see `internal/core/observe/logger/level/CLAUDE.md`
- `app/health/` — see `internal/core/app/health/CLAUDE.md` (startup, readiness and liveness as three types, ADR 0060)
- `data/codec/scratch/` — see `internal/core/data/codec/scratch/CLAUDE.md`
- `data/docstore/` — see `internal/core/data/docstore/CLAUDE.md` (the two port families — one engine takes no context, the other cannot lose one — the values and the index declaration, ADR 0110, ADR 0139, ADR 0160)
- `observe/profiling/` — see `internal/core/observe/profiling/CLAUDE.md` (the profiles' values and codes, and why there is no port — ADR 0121, ADR 0160)
- `crypto/key/` — see `internal/core/crypto/key/CLAUDE.md` (a directory, no Go code: the key formats' code packages, `jwk` alone today)
- `observe/logger/middleware/` and `observe/logger/sink/` — see their `CLAUDE.md` (directories, no Go code: the code packages of the logger engine's decorators and terminals, one per engine package that declares a code); `observe/logger/writer/{journald,nettransport,rotfile}/` — one `CLAUDE.md` each, the writers' codes beneath the registry (ADR 0160)
- `data/codec/{asn1,baseenc,bson,cbor,csv,flatbuffers,form,jcs,json,jsonpatch,jsonschema,msgpack,multipart,ndjson,pem,strictjson,tlv,toml,xml,yaml}/` — one `CLAUDE.md` each: the codes and sentinels of the service package at the same path (ADR 0160)
