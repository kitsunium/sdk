# S04 · shared primitives

[SDK #1687](https://github.com/kitsunium/sdk/issues/1687) separates shared
mechanisms from application policy. See [ADR 0267](../../adr/0267-shared-primitives-have-independent-import-paths.md)
for ownership and [the S01 inventory](../packages.tsv) for the source paths.

## Update imports

Paths in this table are relative to `github.com/kitsunium/sdk/pkg/v1/`.

| Source | Destination | What to import |
| --- | --- | --- |
| `app/id` | `id` | Identifier schemes, generators and parsers |
| `app/lock` | `lock` | Memory and file leases, renewal and fencing |
| `app/events` | `events` | Bus, typed handlers and subscriptions |
| `app/validation` | `validation` | Rules, reports, tags and paths |
| `app/resilience` | `backoff` | Backoff, jitter and retry hints |
| `app/scheduler` | `schedule` | Every, Parse and ParseInLocation |
| `app/statemachine` | `transition` | Step, Trigger and ParseTrigger |
| `app/health` | `probe` | Check, SelfCheck and registration |

The server accepts a registry with just `AddReadiness` and `AddLiveness`.
The forwarding observer takes `func() statsbridge.ForwardStats`. See the
[independent client](testdata/primitives_test.go) for implementations and
the [application adapter](../../../internal/service/app/forward/metrics_external_test.go)
for a real forwarding engine.

## Reproduce

From the repository root, use the toolchain in `go.work` and Node.js.
Prime the Go module cache first. The external clients disable the module
proxy and automatic toolchain downloads. Their local module replacements
qualify the checkout. Release resolution is a separate check.

```sh
node docs/migration/primitives/graph.mjs
node docs/migration/primitives/run.mjs
node docs/migration/errors/run.mjs --check
(cd e2e && GOWORK=off go test -count=1 -p=1 -parallel=1 ./integration/config/... ./integration/consensus/transform)
```

The graph check uses Go source selection for all cells in
`scripts/ci/platforms.sh` and the extra Linux tags from S01. It inspects
production, internal test and external test imports. A cross-platform
selection is not a test execution. The external module also checks the
transitive imports of its own test binary. Missing or skipped cases cause
the client to fail.

The four configuration clients compile in separate test binaries to isolate
codec registration. The snapshot test uses an in-memory consensus cluster.
The three-node network failure and recovery trials belong to F27.
