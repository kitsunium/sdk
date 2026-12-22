# ADR 0267 — Shared primitives have independent import paths

- **Status** Proposed on 2026-12-20 for [SDK #1687](https://github.com/kitsunium/sdk/issues/1687)
- **Date** 2026-12-20
- **Area** SDK package boundaries
- **Need** decision
- **Amends** [ADR 0155](0155-every-layer-groups-its-packages-by-family-and-a-path-may-move-while-v0.md) and [ADR 0171](0171-a-module-per-family-and-a-version-is-never-reused.md)
- **Related** [ADR 0160](0160-every-service-has-a-core-and-a-code-keeps-its-value-when-it-moves.md) and [ADR 0035](0035-pp-range-ownership-enforcement.md)

## Context

Removing the application family would break cache leases, stream fencing,
secret rotation, JSON Schema validation, server health checks and metrics.
A product using the SDK needs these mechanisms without pulling application
policy into the primitive packages. The [S01 inventory](https://github.com/kitsunium/sdk/blob/7458ef6cbb328aed085cbc828423c6221f21e685/docs/migration/packages.tsv)
and [split symbols](https://github.com/kitsunium/sdk/blob/7458ef6cbb328aed085cbc828423c6221f21e685/docs/migration/symbols.tsv) name the original owners.

## Decision

Publish each independent domain under `github.com/kitsunium/sdk/pkg/v1`
in its own module. The service and core share a domain name. A domain
can also expose an existing kernel mechanism directly through a thin facade.

| New package | Responsibility | Policy left with the application |
| --- | --- | --- |
| `id` | Generate and parse supported identifiers | Which identifier a request uses |
| `lock` | Exclusion, leases, renewal and fencing tokens | Resource selection and coordination across workers |
| `events` | Typed in-process delivery | Routing, durable relay and delivery policy |
| `validation` | Compose constraints and produce located reports | How a configuration failure affects startup |
| `backoff` | Compute delays and read a retry hint | Whether an operation may be retried |
| `schedule` | Calculate the next instant for cron and fixed intervals | Job admission, execution and overlap |
| `transition` | Describe state changes and parse their triggers | Evaluate guards, persist state and run hooks |
| `probe` | Register readiness and process-local liveness checks | Execute probes, aggregate status and drain |

The first four packages move in full. Existing callers change their
imports. For split packages, the remaining application APIs consume the
same underlying types and functions until their own destination is
qualified. They have no second parser, retry algorithm or trigger table.

Move the complete error ranges with their owners. Calendar parsing owns
`0.3.43`, probe checks own `0.2.29` and transition triggers own `0.2.56`.
The scheduler, health registry and workflow engine retain their other
ranges. Numeric values and reasons survive the move.

### Dependency direction

A registry supplied to `server.RegisterHealth` implements two methods,
`AddReadiness` and `AddLiveness`. The client can implement these using
`probe.ReadinessCheck` and `probe.LivenessCheck`. A readiness refusal
stops registration. If liveness is refused, readiness remains registered,
as it did before the split.

`statsbridge.Forward` accepts a callback returning `statsbridge.ForwardStats`.
The adapter at the call site projects the producer's state to two gauges
and six counters. Keeping retry timing and worker state out of the callback
lets products monitor other forwarders. Collection reads the callback once
and reports a consistent snapshot.

## Consequences

There are more module versions to qualify independently. The release
census uses `go.work`. The integration tests that need a configuration loader
or a consensus engine belong to the consumer suite. Each codec gets a
separate test binary because format registration happens at import time.

[Qualification](../migration/primitives/README.md) includes test imports,
cross-platform source selection and a product outside the workspace.
The inventory from S01 and measurements from S02 remain historical evidence.
