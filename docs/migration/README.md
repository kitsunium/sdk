# SDK to Framework migration inventory

[MIG-S01](https://github.com/kitsunium/sdk/issues/1684) · [SDK ledger](https://github.com/kitsunium/sdk/issues/1683) · [execution order and ticket links](https://github.com/kitsunium/framework/issues/1)

The source is [12382916293b103da4751c8dd2f24e1276f8c65b](https://github.com/kitsunium/sdk/tree/12382916293b103da4751c8dd2f24e1276f8c65b), the 2026-12-18 head of origin/main, including #1633 and #1681. No commits separate it from the SHA in the pilot. Framework has no commit at this point. These are proposed destinations for [F01](https://github.com/kitsunium/framework/issues/2) to ratify. No feature or source removal is certified here.

## Reproduce the census

Use a full Git checkout containing that object, tar, Node 22 and Go 1.27.5 with the modules available from the cache or proxy. The original source used Go 1.27.4. The current tree requires 1.27.5. Run from the repository root in order.

```sh
node --test --test-concurrency=1 docs/migration/inventory.test.mjs
node docs/migration/run.mjs --check
node docs/migration/run.mjs --current
```

- `--check` extracts the exact source SHA into a temporary directory, builds the inventory and compares all five generated TSVs byte for byte. `--write` regenerates them from that same SHA after a reviewed decision in `routes.mjs`. Never hand-edit the outputs. The historical issue register is a separate editorial input.
- `--current` scans committed HEAD for reverse edges, then prints the source delta against that SHA outside this reporting directory. It does not update the baseline. Review each new or changed path before transfer. A clean baseline check alone cannot qualify HEAD.
- The scanner runs one module and one platform at a time, with `GOWORK=off`, `CGO_ENABLED=0`, `-mod=readonly` and one Go worker. It uses the 12 cells of `scripts/ci/platforms.sh` and a Linux amd64 source-selection probe with `integration,localstack,dmcrypt,loopdebug,goexperiment.simd,race`. The latter selects files only. It does not run race detection, SIMD, privileged operations or integration tests. A failed list operation aborts the census. Untried tag combinations and cgo remain unqualified.

## Reconciliation

| Input at the source SHA | Count | Check |
| --- | ---: | --- |
| Tracked files | 11,537 | Nearest package directory plus shared assets, disjoint |
| Go modules | 33 | 29 in go.work, 4 auxiliary in design/sdk.yaml, excluding the genindex fixture as in scripts/ci/go-modules.sh |
| Indexed paths | 397 | 103 pkg/v1, 233 internal, 40 framework plus 4 connectors, 17 third-party |
| Additional Go paths | 27 | 15 auxiliary paths, 11 app probes and one eBPF smoke probe |
| Go files | 6,213 | 6,192 selected, 18 outside the matrix or generator-only, 3 in the fixture module |
| Package decisions | 424 | 267 retained, 12 rehomed, 118 moved, 27 split with 1,169 exact exceptions |
| Design | 385 | 12 registration packages have no surface file. The 844 behaviour models are counted separately |
| Error codes | 1,028 | Unique code values joined to their allocating declarations in docs/api |
| Direct SDK edges | 3,259 | 1,291 production, 392 in-package test, 1,576 external test. 105 depend on the selection |
| Test files | 3,066 | 26 paths rely on consumers, integration drivers or probes for coverage |

## Changes on main before the first transfer

The tables keep the source SHA above. The comparison point is [212054be0](https://github.com/kitsunium/sdk/commit/212054be012bfc289d5fd6aa60371326bca40ad9), before adding the inventory itself. The scanner and inventory builder found 11,546 tracked files, 33 modules and the same 424 package assignments. All 1,169 symbol exceptions, 3,259 import edges and 21 unselected files match the original tables byte for byte.

- [#1680](https://github.com/kitsunium/sdk/pull/1680) added ADRs 0255–0263 and replaced the private Linux `rawConnProvider` interface with `syscall.Conn`. The `docs` asset count went from 301 to 310 and `internal/service/net/server` went from 274 to 273 files.
- [#1709](https://github.com/kitsunium/sdk/pull/1709) added the database close-error regression test in `framework/internal/app`. The package went from 382 to 383 files and from 166 to 167 test files. Carry this test with `openDatabase` to F14. A failed close must be logged without leaking the driver's diagnostic through either the returned error or the log. The follow-up also tests the boolean results of the two error accessors and how the process launcher remembers a refused cgroup clone.
- For S02, capture the current behaviour alongside the original fixtures. Consumers of `errs.PublicOf` and `errs.PrivateOf` now read a message and a presence flag. The [renamed types](https://github.com/kitsunium/sdk/pull/1680) include `ssh.Identity`, `encwrite.Writer`, `tee.Sink`, `plug.MailSender` and `flatbuffers.BytesSetter`. These API changes leave the handoff owners unchanged.

## Reading the tables

1. [packages.tsv](packages.tsv) has one row per Go directory. Targets are relative to the named repository. The ticket owns the transfer or public contract. Cleanup identifies the source audit during J5. A retained primitive must survive that audit. Private layer names describe ownership within the destination, never a public import path.
2. [symbols.tsv](symbols.tsv) overrides the package default once per original declaration. For exported symbols, prefix the source ID with `go:github.com/kitsunium/sdk/` for the index key. All platform spellings of a key share one decision. A split type carries its declared methods unless a more specific decision applies. The scanner joins genindex with the file declarations in kit’s `design/behaviour/<package>/classes.yaml` for private methods. Those rows use kit’s receiver spelling, including the pointer marker. Unlisted helpers retain the package default. Review tests and fixtures with the capability they exercise. Initializers and registrations belong to their provider and must become explicit per-instance choices. A public alias never permits a second implementation. The auxiliary SQL test lies outside genindex.
3. [imports.tsv](imports.tsv) joins on `to = source` for direct dependants. Count distinct callers across scopes, including external tests of the same path. `*` covers all 13 selections. Other rows list the exact variants. This is the intra-SDK graph. External imports are still checked for a dependency on the new framework. [unselected.tsv](unselected.tsv) names every remaining Go file and its constraint or fixture.
4. [assets.tsv](assets.tsv) covers tracked files outside the package directories. The listed team owns the shared infrastructure. Per-package design content, behavioural models, benchmark fixtures, documentation and tests follow their capability. Regenerate through the pinned kit, genindex, and repository targets. Keep the historical ADRs intact.
5. [issues.tsv](issues.tsv) freezes 367 open SDK issues excluding pull requests and the MIG series, ordered by GitHub number on 2026-12-18. Use `https://github.com/kitsunium/sdk/issues/<sdk_issue>`. The cohort digest covers the original IDs and titles. Future owner and review ticket are editorial decisions. 242 route to SDK and 125 to Framework. The 32 blockers require explicit disposition before their capability passes, including intermittent failures. The 335 deferred items remain open. No duplicate was confirmed. A duplicate requires a different issue number in the register. For example, #1608 concerns retry after refusal and #1612 concerns a permanent stop marker after a successful partial read. Keep these separate. The future owner may differ from a prerequisite or downstream check. S12 investigates #1278 and #1366 before F24 takes over the journal. F14 must exercise #1678 against the SDK document store.

For paths with no local tests, use `framework/app/initgraph_external_test.go` and `notrace_external_test.go` for registrations and app probes, `pkg/v1/observe/logger/fromconfig_external_test.go` for writer registration, the NATS and Redis integration drivers for broker rows and shared servers, and the eBPF cgroup suite alongside its smoke probe. A file count establishes no passing result.

Consensus forwarders use the bindings in `design/app/consensus.yaml`. Wire operations stay with F23. Storage constructors, offline maintenance and snapshot recovery follow their implementations to F24. Node and transport builders belong to F25. For example, `NewMemoryLog` and `NewMemoryNetwork` serve different capabilities despite their common prefix.

## Code and format owners

Join `docs/error-codes.yaml` on package and constant. The allocating symbol's effective owner controls the code, including its reason and public/private representation. Preserve original values and failure vectors for S02. Aliases do not allocate codes. S03 owns the public error contract. For each encoding the producer's effective owner also owns its parser, rejection rules and golden vectors. The following cross-package boundaries take priority when choosing reference suites. Test paths are relative to the source SHA.

| Boundary | Owner and ticket | Reference test |
| --- | --- | --- |
| Dotted codes and masks | SDK S03 | internal/kernel/errs/code_external_test.go |
| Identifiers | SDK S04 | internal/service/app/id/ulid_external_test.go |
| HTTP/1.1 messages | SDK S05 | internal/service/net/http1/corpus_external_test.go |
| HTTP/2 frames and HPACK | SDK S05 | internal/service/net/http2/differential_external_test.go |
| Serialization and compressed envelopes | SDK S06 | pkg/v1/data/codec/compressed_external_test.go |
| Transform streams | SDK S06 | pkg/v1/data/transform/transform_external_test.go |
| Segment records and torn tails | SDK S07 | internal/kernel/fs/seglog/tail_internal_test.go |
| Queue receipts, stream offsets and document changes | SDK S07 | internal/service/data/{queue,stream,docstore}/conformance_external_test.go |
| Settings and configuration sources | Framework F06 | internal/service/app/config/file_source_external_test.go |
| Store revisions and application migrations | Framework F14 | framework/internal/app/revisions_test.go |
| Consumer retry and delivery | Framework F16 | internal/service/data/queue/consume_lease_external_test.go |
| Workflow journal | Framework F17 | framework/internal/app/workflow_engine_test.go |
| Mail spool records | Framework F18 | internal/service/app/mail/spool/disk_external_test.go |
| Forward backlog and OTLP export | Framework F19 | internal/service/app/forward/compress_external_test.go |
| Update checksums | Framework F20 | framework/internal/service/selfupdate/checksum_external_test.go |
| Access and privacy policy | Framework F21 | framework/internal/app/privacy_app_test.go |
| Raft peer frame versions | Framework F23 | internal/service/app/consensus/wire/metav4_external_test.go |
| Raft journal, snapshots and machine restore | Framework F24 | internal/service/app/consensus/conformance_internal_test.go and machine/atomicrestore_external_test.go |
| Peer transport and stream framing | Framework F25 | internal/service/app/consensus/tcp_internal_test.go |

## Handoff

The [S02 consumer suite and measured budgets](reference/README.md) pin the starting revision and the integrated inventory separately. Keep the synthetic inputs and the expected refusals with their destination owners.

S02 captures observed behaviour and budgets after F01. Until [F28](https://github.com/kitsunium/framework/issues/29) verifies the external product, a destination entry authorizes no deletion. For every removal record the original ID, the verified destination SHA and test evidence or explicit retirement decision, then the SDK removal commit in the cleanup issue. Reconcile HEAD changes separately. Keep this inventory pinned after moves. Revert the inventory change alone to roll back S01. No runtime, tag or published module changes are required.
