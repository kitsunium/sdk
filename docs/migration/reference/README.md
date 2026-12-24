# Source clients and transfer checks

[MIG-S02](https://github.com/kitsunium/sdk/issues/1685) · [composition decision](https://github.com/kitsunium/framework/issues/2#issuecomment-7877019984) · [consumer qualification](https://github.com/kitsunium/framework/issues/3)

Keep the migration input `12382916293b103da4751c8dd2f24e1276f8c65b` and the integrated inventory `7458ef6cbb328aed085cbc828423c6221f21e685` separate. The first is the behaviour to preserve. The second includes #1680, #1709 and the inventory. Neither requires any future Framework code. Each JSON report is named for the complete Git revision it measured.

## Replay

Use a full SDK checkout with both commit objects, Linux amd64, an executable temporary filesystem, Git, tar, Node 22.23.2 and Go 1.27.5 on PATH. The toolchain must be installed locally. Use a host that permits IPv4 loopback on ephemeral ports and private temporary directories. Run one command at a time from the repository root. CPU, kernel and tool versions are recorded for comparison. Missing prerequisites are failures. No live cloud account, running broker, developer checkout next door or production data is used.

```sh
set -eu
r=docs/migration/reference
a=12382916293b103da4751c8dd2f24e1276f8c65b
b=7458ef6cbb328aed085cbc828423c6221f21e685
out=$(mktemp -d)
node --test --test-concurrency=1 "$r/metrics.test.mjs" "$r/archive.test.mjs"
for rev in "$a" "$b"
do
  node "$r/run.mjs" --check "$r/results/$rev.json"
  node "$r/run.mjs" --record "$rev" "$out/$rev.json"
  node "$r/scenarios.mjs" "$rev" "$out/$rev.scenarios.json"
  diff -u "$r/results/$rev.scenarios.json" "$out/$rev.scenarios.json"
done
node "$r/run.mjs" --compare "$out/$a.json" "$out/$b.json"
```

The runner extracts the named commit, constructs `example.org/s02` outside the SDK namespace and resolves the source modules only from that archive via temporary replacements. It disables workspace and proxy resolution, checks the dependency graph and builds each unstripped consumer separately with `-trimpath -buildvcs=false`. Source measurements exercise public APIs. The separate failure suite uses the source workspace to reach its existing internal tests. Neither constitutes a candidate-proxy or published-module test. Those are independent gates in F02. Outputs use exclusive creation. Use fresh paths for new measurements. Never edit a report or reset the historic budget to accept a change.

## Observable contracts

All seven clients must exit zero with no unexpected output. The runner validates the measurements on stderr. A timeout, unexpected refusal, wrong value, missing test or ignored test fails qualification. Fixtures contain only synthetic values.

| Client | Input, result and failure boundary | Target |
|---|---|---|
| cli | Default fail-safe command writes exactly `ok` followed by LF. The missing-store probe exits 78 with the missing provider named on stderr. | F12, F13, F14 |
| tcp | IPv4 loopback, ephemeral port, two writes forming the four bytes `ping`. Read all four back, close, drain. Independent writes need not arrive separately. | F08 |
| http | Without a TLS or plaintext choice, require `PlaintextRequired`. Explicit plaintext then serves GET /status over HTTP/1.1 with 200, text/plain and exactly `ready`. | F09 |
| codec | The JSON bytes `{"Value":42}` round trip. A lone opening brace fails decoding. Preserve the committed corpus under `pkg/v1/data/codec/testdata/json-golden`. | S06, F07 |
| queue | Publish `job` in memory. Match identifier, payload and first delivery count, acknowledge by receipt and check the queue is empty. The lease test rejects stale acknowledgements. | S07, F16 |
| store | Insert `a=42`, reject duplicate `a=43` with `DocumentExists`, close, reopen the same filesystem and read 42. The synthetic snapshot and journal directory are confined to the trial. | S07, F14 |
| cluster | Bootstrap three volatile voters. Propose the bytes `abc` to an elected leader and require exactly 3 on each machine after its applied token. Only a definite not-leader refusal is retried. | F23–F27 |

## Measurements and budgets

Each [result](results) records nine fresh processes per client and revision. A separate process with `GODEBUG=inittrace=1` identifies initializing SDK packages and is excluded from timings. This warms the executable in the OS cache. Cold time in microseconds measures launch through validated execution and shutdown, including process creation, instrumentation, filesystem sync or election where relevant. It is not a request latency or a cold disk measurement. The runner counts runtime allocation events and bytes around the first operation, including any workers active during it. It also records binary bytes, direct and transitive SDK packages returned by `go list -deps`, goroutines at entry, and top-level files left by the trial. Any pre-existing file at entry fails the probe. This does not monitor every syscall or transient file.

Use the median of nine to limit the influence of a delayed process. The median absolute deviation (MAD) describes the spread. For each measure the upper limit is the median plus the larger of three MADs and the rounded-up tolerance below. The candidate median must fit the recorded limit. A different toolchain, host description or measurement fingerprint invalidates the comparison. Rebuild both on one host if necessary.

| Metric | Minimum tolerance | Reason |
|---|---:|---|
| Fresh-process time | 10% | Scheduling, disk flushes, loopback and elections vary between processes |
| Allocations and bytes allocated | 5% | First-use buffers and worker scheduling can change first-command totals |
| Executable size | 2% | Linker layout and build metadata can move even for an equivalent graph |
| SDK package count and goroutines at entry | 0% | New dependencies and background activity require explicit review |

Initializers, package names, output and file sets are checked separately. For a transfer that deliberately changes imports, map source paths to [S01 owners](../packages.tsv) and record the approved path delta with the target report. Do not ignore a failing comparison. A new measurement only qualifies its own platform. No cross-build counts as a runtime result.


## Recorded Linux reference

The archived run used Go 1.27.5, Node 22.23.2, amd64, CGO disabled and one Go worker. Each row has nine cold observations on each revision plus two separate initialization traces. The report holds all observations and numerical limits, including allocated bytes. Times below include the work of the scenario.

| Client | Source median µs | Source MAD µs | Time limit µs | Integrated median µs | Source allocations | Allocation limit | SDK packages |
|---|---:|---:|---:|---:|---:|---:|---:|
| cli | 7,186 | 1,174 | 10,708 | 8,914 | 348 | 366 | 132 |
| tcp | 22,919 | 9,701 | 52,022 | 7,469 | 125 | 132 | 28 |
| http | 12,817 | 2,090 | 19,087 | 10,191 | 347 | 365 | 28 |
| codec | 9,850 | 2,936 | 18,658 | 10,778 | 63 | 67 | 61 |
| queue | 5,862 | 552 | 7,518 | 6,286 | 24 | 26 | 21 |
| store | 48,694 | 11,603 | 83,503 | 36,658 | 363 | 382 | 22 |
| cluster | 338,122 | 13,880 | 379,762 | 358,245 | 2,154 | 2,328 | 36 |

The comparison passed on this VM. The cluster median rose to 2,218 allocations. Startup spread is large, particularly for TCP and persistence. Remeasure both sides on the same host before a transfer. A difference within this band does not establish a speedup. All seven started with one goroutine visible at entry. The CLI pulls 132 SDK packages, and the general codec pulls 61. These are source costs to revisit with the optional imports in F05–F07 and F12.

## Failure, format and recovery ledger

[scenarios.tsv](scenarios.tsv) names the exact source test, its expected outcome and the ticket accountable for the target check. The runner requires an explicit pass event for every name and rejects every skipped or failed test or subtest. It reads private fixtures only in the source test suite. Rebuild public contract vectors from these expectations on the target. For every revision, retain the original sources in Git and the registry and fixture fingerprints in its `.scenarios.json` report.

- **Commands and network.** The product refusing an absent store and the early server shutdown are exercised in `framework/app` and `pkg/v1/net/server`. The client tests cover a fixed four-byte echo, an explicit plaintext choice and the TLS refusal. The HTTP probe's initial refusal without `Plaintext()` is a source contract, not a new network defect.
- **Codes.** The authoritative mapping is `docs/error-codes.yaml` at each source commit. Preserve all 1,028 entries, including `0.2.11.5` (already started), `0.2.11.66` (plaintext choice required), `0.3.80.2` (existing document) and `0.2.57.2` (not leader). S03 owns the public error shape. The allocating owners follow the [inventory](../README.md). The code registry is fingerprinted as bytes. The JSON golden set, generated fixtures, app probes and other files under `testdata/` are bound to their Git paths, modes and blob IDs by a second digest. To inspect, use `git ls-tree -r --full-tree "$a" | grep /testdata/`. Fingerprinting the corpus does not execute every fixture.
- **Data.** The stale-lease test exercises receipt ownership. The store client reopens the persisted JSON with the same key function after an attempted duplicate. The segment log suite distinguishes an incomplete tail from damage. Neither an acknowledgement of another delivery nor a recovery from corrupt bytes may be silently substituted for the expected refusal.
- **Replication.** Use the split message header and entries, snapshot metadata versions 2 to 4, retired keys, sessions and publication boundary in the selected tests. Keep the tests for loss of leader, loss of quorum, healed partitions, storage failure and interrupted installation. The TCP suite creates disposable certificates and private directories during the test. No key material or live state is part of these reports. The partition suite uses an in-memory network and virtual time. The three-node TCP suite runs in one process. Production-like F27 still needs independent nodes, real network faults and recovery.

## Interpreting a difference

A failure on the frozen source is a source finding. Link its original ticket when known, keep the failing observation and retest it separately. The [historical register](../issues.tsv) remains the disposition log for the 32 blockers, including issues outside these seven clients. A passing source followed by an unexpected target failure, lost check or exceeded budget blocks the transfer. Record an intentional API break with its mapping and equivalent behavioural proof. A missing platform, unavailable service or skipped scenario is outstanding. Do not repair a failure by removing data, rewriting a tag or rewriting the baseline.

For rollback discard only the new consumer or report in question, retain both immutable source commits and rerun the previous pair. No SDK runtime changes, tag creation or test-data rewriting are part of this procedure.
