# internal/service/app/consensus/ — reference

Moved unchanged from `internal/service/app/consensus/CLAUDE.md` (ADR 0253); each section keeps its title.

## Purpose

The Raft engine of ADR 0152 and everything it ships: the event loop over the
step function (`raft/`), the storage actor, the apply goroutine, snapshots
in checksummed chunks, the segmented file log and its recovery procedure,
the no-space guard over the log quota and the free space (`space.go`),
the file snapshot store, the data directory with its lock, stamp and stop
markers, the offline operations (`Init`, `Recover`, `RestoreSnapshot`,
`Inspect`, `ClearQuarantine`, `ClearQuarantineWith`, and `Preflight`, which measures the disk's
fdatasync against the timing contract, `preflight.go`), what a non-member observer reads and
rebuilds from (`Node.ReadCommitted`, COMPACTED below the log's first
index; `OpenSnapshot`, SNAPSHOT_CORRUPT at the end of a stream that
differs from its metadata; `ImportObserved`, a snapshot and the tail read
after it, its chain checked from the snapshot's `ChainTip` before anything
is written, grouped as an `ImportParams`), a node presented as a replicated
`data/stream` `Stream` (`NewStream`, `stream.go`, #832: one partition, the
offset a log index, one framed command entry per record proposed in order,
the instant of the append carried in the entry, every other entry skipped
by a read, `OFFSET_TRIMMED` below the log's first index, a `Waker` on the
node's status, an `OUTCOME_UNKNOWN` answered `STREAM_BACKEND_FAILED` with
the token `TokenOf` reads when this node appended it, no cursor — a
consumer's `Committer` is its own store), the incremental backup that
pairs the snapshot's export with the log's (`Node.ExportBackup`, a snapshot and the committed tail
after it in one framed file; `Node.AppendBackup`, the tail since a
`BackupPointValue`; `VerifyBackup` and `RestoreBackup` over a `BackupParams`,
`backup.go`, #927), the client sessions of ADR 0241 (`Node.OpenSession`,
`Node.ProposeSession`, `session.go`: a command applied at most once per
session and sequence, whatever its retries, #918), the mTLS TCP transport
over `net/tlsid` and
`net/server.Admission` (ADR 0174), and the in-memory doubles. It declares no
code: it raises the core's. The state machines a product plugs in — the
durable, batching `SQL` machine and the reference `KV` — are `machine/`'s
(#916), which imports nothing of this package.

Platforms. The data directory's lock is `fs/flock`: where it has none
(`flock.Native` false — illumos and Solaris, ADR 0144) `NewDataDir` refuses
with `proc.UnsupportedPlatform` before writing anything, and the suite asserts
that refusal and skips what needs a directory. The free-space gauge
(`consensus_fs_free_bytes`, `fsfree_*.go`) is read with statfs(2) on Linux,
macOS, FreeBSD, DragonFly and OpenBSD and with GetDiskFreeSpaceEx on Windows;
on NetBSD, illumos and Solaris, whose statvfs(2) the standard library does not
wrap, it is not published (`TestResourceMetrics` asserts both). A sender
link (control or data lane) is held to three bounds on bytes its peer never
acknowledges (#1116). The write deadline (`WriteTimeout`) holds everywhere,
for a write that blocks. The kernel's bound, `WriteTimeout` again, set by
`boundUnacknowledged` at each dial: TCP_USER_TIMEOUT on Linux
(`unacked_linux.go`), TCP_RXT_CONNDROPTIME on macOS (`unacked_darwin.go`) and
TCP_MAXRT on Windows (`unacked_windows.go`), the last two in whole seconds
rounded up; FreeBSD, OpenBSD, NetBSD, DragonFly, illumos and Solaris have
none (`unacked_other.go`). The read-silence bound holds everywhere, and is
the only one on those: a link written on while nothing was read from its
peer, on any connection, for twice the maximum election timeout (the node
sets it at each sweep, `boundSilence`) is closed and the next batch dialled
again (`TCPTransport.silent`, `TestTCPLinkSilentPastTheBoundIsDialledAgain`).
`consensus_links_aborted_total{reason}` counts the links the kernel aborted
(`user_timeout`, a read ended by ETIMEDOUT, or WSAETIMEDOUT) and those the
silence closed (`read_silence`).

## Lanes

| Lane | How |
|---|---|
| unit, cluster, disk, TCP | `go test -race ./...` |
| conformance (#1114) | `go test -run TestConformance .` (part of the unit lane): `conformance_internal_test.go` runs one row per sentence of `internal/core/app/consensus/gen_ports.go`, the sentence quoted in the row's name, over every engine of the port — `everyLog()` (`NewMemoryLog`, the file log of a data directory on 64 KiB segments), `everySnapshotStore()` (`NewMemorySnapshots`, `newFileSnapshots`), `everyTransport()` (a `MemoryNetwork` pair with its admission model on, two `TCPTransport`s over a test CA on loopback); `TestConformanceRowsQuoteThePorts` parses the port file and fails on a sentence it does not say. The memory doubles skip, by name and naming the sentence, the rows that need durability — a synced entry no longer depending on the buffer it was appended from (the double keeps the caller's), every reopen of the log, the stamp's reopen, a committed snapshot and a spool read again by a store opened again — and, on the transport, the frame above `PeerQueueBytes` dropped and counted (the double bounds a lane by frames, counts nothing) and `Unreachable` (the double is no `UnreachableReporter`). Two divergences the rows go around and say so: `MemoryLog.CompactPrefix` past the end with no term succeeds where the file log refuses it (the rows compact through `compactLog`, as the engine does), and an offer above the receiver's bound ends a TCP stream on a reset where the double answers FRAME_INVALID; an install refused with a code `sentinelByCode` does not hold (SNAPSHOT_CORRUPT) reaches a TCP sender as OUTCOME_UNKNOWN and a memory one as itself, so the row refuses NO_SPACE |
| fault points (D15, #1113) | `go test -run TestEveryFaultPoint .` (part of the unit lane): the real data directory behind `faultfs_internal_test.go`'s `faultFS`, the shim behind the one fault seam every write, sync, rename and removal of the log, the snapshot store, the stamp, the markers and the offline operations goes through (`diskFS`, `disk.go`; production is `osDisk`). Six top-level tests, one per scenario — an append batch across two rotations, a compaction dropping a segment, a cut published then retained, an install spooled then committed, a `Recover`, `TruncateAndStaySilent` — each run once to count its N operations, then at every k in 1..N with operation k failed (EIO, ENOSPC for a write) and the power cut at the end, and with the process stopped at k and the bytes written since each file's last sync kept, dropped or torn at 4 KiB pages; the directory reopened is judged by the package's oracles (not quarantined, no acknowledged entry, commit or snapshot lost, an interrupted offline operation completing when run again to the state a run without faults leaves, `Inspect` reading it). A directory entry is taken as durable once its call returns: the shim does not revert a rename or a removal a directory sync did not follow. Each scenario is sized to a few seconds under race, well inside a shard's 60 s; the #417 reorder of `writeBatch` fails the append scenario at operation 18 of 73 |
| simulator soak | `CONSENSUS_SIM_SOAK=1 go test -run TestSimSoak ./raft/`; a seed replays with `CONSENSUS_SIM_SEED` |
| fuzz | `go test -fuzz` on the targets of `wire/` and this package, and on `raft/`'s `FuzzStep`, the step function under the simulator's invariants (#924); nightly in CI (`scripts/ci/consensus-fuzz.sh`, `FuzzStep` 10 minutes) |
| alloc (race off) | `//internal/service/app/consensus:consensus_alloc_test` in `tools/alloc-lane-targets.txt` (`bazel test --config=alloc` it, or `go test -run 'TestALeaderTurnEncodes|TestATurnThatChangesNothing|TestAFrameWithoutEntries|TestApplied1Keeps' .` race off): `filelog_alloc_internal_test.go`, `receive_alloc_internal_test.go`, the leader turn's budgets of #912 and applied1's of #1109 (`applied_alloc_internal_test.go`, with `appliedwait_internal_test.go`; `sendshared_alloc_internal_test.go`, with `sendshared_internal_test.go` for its helpers; `publish_alloc_internal_test.go`, a turn's publication that changed nothing at 0 and a frame without entries at 1; the target's `-test.run` naming the gates) and the package's copy of `allocwindow_test.go`, nothing else of the suite |
| alloc (D15) | `make test-alloc` (race off): `gen_perf_test.go` in `raft/` and in `wire/`, written by kit gen from `design/sdk.yaml`'s budgets over each package's `perf_fixtures_test.go` — the leader's `Step` on an append response (1) and the follower's on 64 entries (1, the entry slice: 65 before #1110 and left there until L1's audit), `AppendMessage`, `ParseMessage` and `ChainSum` (0) — and `TestTheRecordCodecAllocatesNothing` (`recordcodec_alloc_internal_test.go`, counted with `allocwindow_test.go`), the log record codec's 0; the bounds D15 revised are ADR 0152's amendment of 2026-11-12 (#921); `Propose` on three memory nodes is no budget — kit's 60 000 calls with the collector off hold some 2 GB — and is `BENCH.md`'s `MEM/propose` row |
| bench | `go test -run '^$' -bench BenchmarkFileLogEntries -benchmem ./` (`filelog_bench_test.go`), `-bench BenchmarkApplied1` (`applied_bench_test.go`); numbers in `BENCH.md` |
| dm-crypt | `testdata/dmcrypt/run.sh [iterations] [negative] [ext4\|xfs] [zerofill\|fallocate] [fdatasync\|rwfdsync]` (Docker, privileged): fsync latency, G1's preallocation row (`TestDMCryptPreallocBench`, #922), G1's paired sync path row (`TestDMCryptSyncPathBench`, ADR 0190's shape, #923) and power cuts through LUKS, on ext4 or xfs; with `fallocate` or `rwfdsync` the file log's suite and fuzz seeds run first on that filesystem, every log fallocated (`CONSENSUS_PREALLOCATE=fallocate`) or writing `RWF_DSYNC` (`CONSENSUS_SYNC_PATH=rwfdsync`), and with `rwfdsync` the power cuts too; results in `testdata/dmcrypt/RESULTS.md` |
| bench (D15, D16) | `make bench-consensus` (part of `make bench`): `bazel run` of the `manual`, race-off `consensus_bench_test`, whose `TestGenerateBenchMD` runs `BenchmarkSegmentedLogAppendSync`, `BenchmarkThreeNodePropose`, `BenchmarkTCPCommit` and the synctest simulator over the RTT matrix, and writes `BENCH.md` per device (`CONSENSUS_BENCH_DEVICES=name=dir,…`, else `.bench/consensus` and `/dev/shm`), keeping the hand-run part from `## Hand-run micro-benchmarks` on, which only its own commands refresh (`keepHandRun`, `zzbenchmdkeep_internal_test.go`), and failing before it measures anything when the existing `BENCH.md` cannot be read rather than writing over it as empty (`benchBefore`); `make profile-consensus WAVE=…` then `make benchstat-diff BEFORE=… AFTER=…` compare two waves (#911). #912's second criterion (#1364) is three of its sections: `TURN/followers=N`, the leader's loop turns at 1 000 proposals/s kept raw by a test `Meter` (`BenchmarkLeaderLoopTurnAt1000PerSecond`, `loopturn_bench_test.go`), `ENC/followers=N`, a turn's bytes shared against per follower (`BenchmarkLeaderTurnEncoding`, `turnencoding_bench_test.go`), and the A/B lane's verdicts on them, committed under `testdata/bench/` and copied; #920's third criterion (#1365) is the section `TCP/<device>/paced+stream`, the data lane's commit p99 while a snapshot stream paced at 8 MiB/s runs over the same cluster's with none — three windows of one cluster, A, B and A, a learner on tmpfs streamed a snapshot written on the fly by a machine that keeps no state, B / A the ratio bounded at 1.10 and B / `TCP/<device>/paced` printed beside it (`BenchmarkTCPCommitStream`, `streamcommit_bench_test.go`), with the lane's verdicts on it, `cstream-*.verdict.md`; `CONSENSUS_BENCH_ONLY=stream,turn,enc,ab` measures and rewrites those alone, in place (`benchSplice`), `stream` measuring `TCP/<device>/paced` again |
| bench A/B | `scripts/ci/bench-ab.conf`'s suites `cturn` (the TURN rows, head over base, base `ee1f48ba2` or `-f base=bench/912-parent`) and `cenc` (the ENC rows, the head's shared over per-peer): `gh workflow run bench-ab.yml -R kitsunium/sdk -f suites=cturn,cenc -f rounds=40`; the two bench files are self-contained so the lane copies `loopturn_bench_test.go` onto the base, where `turnencoding_bench_test.go` does not build (no `batch` field) and is left out. `cstream` (#920, #1365: `BenchmarkTCPCommitStream` at 8 MiB/s on `data-disk` and `tmpfs`, `paced+stream` over `paced`, both the head's, at most 1.10) and `cstream-scale` (2 and 32 MiB/s, `-f mode=scale`): `gh workflow run bench-ab.yml -R kitsunium/sdk -f suites=cstream -f rounds=20`; `streamcommit_bench_test.go` builds on the generator and on the pacing, so the base leaves it out |

Under Bazel `consensus_test` has 48 shards: under race and coverage the suite
passed the 60 s cap per target once the disk scenarios of #507, #516 and
#524 joined it (4 shards), and the snapshot and disk scenarios of #506,
#512, #513, #515, #520, #525, #526 and #533 brought the slowest of 4 to
28 s on an 8-core machine, too close to the cap on a CI runner (6
shards). The slowest of 6 reached 52 s under coverage on CI, and #648's
scenarios took it past 60 s: Bazel deals top-level tests by index, and
the sums per shard of a `-race -json` run, 43 s for the slowest of 6 on
one machine, are 31 s at 8 (8 shards). Shard 5 of 6 had timed out under
`bazel coverage` on main as well (60.1 s, after its PASS). The suite
waits rather than computes: that shard spent 6.7 s of CPU in 63 s, and
coverage adds 7 % to the whole suite, so no grid shrinks under
`testing.CoverMode()`. Dealt by index (`i % shard_count`), the 10 to 14 s
scenarios (`TestDiskClusterSurvivesFullRestart`,
`TestTheEntriesRecoverKeepsHaveOneTokenOnEveryNode`, the ten election
timeouts of `TestAPinThatEndsCompactsTheLogWithoutAWrite`'s pin) still
paired at 8 and 10: on a loaded machine the slowest of 8 summed 49 to
53 s, of 12 37 to 39 s. #663's tests shifted every index past them, and
shard 3 of 12 timed out under coverage after its PASS: it now dealt
`TestAMetaOfAVersionThisBuildCannotReadRefusesTheOpen` beside
`TestHealthWarnsBeforeTheSnapshotLimit`, and the former's data directory,
on 64 MiB segments, spent 25 of its 26 s scanning the unused tail of the
active segment at reopen, a loop coverage slows six times where it adds
7 % to the suite as a whole. It opens on 64 KiB segments now (0.05 s).
The two heaviest left, `TestReopeningAFollowersLogDoesNotHoldItsHardStates`
(23 s) and `TestTheStartHoldsNoMoreOfTheTailThanItsBudget` (22 s, the
collector at GOGC=10), fill most of a shard wherever they are dealt, so the
rest is spread thinner (24 shards): the sums per shard of a `-race
-covermode=atomic -json` run, 43.6 s for the slowest of 12 on one
machine, are 32.9 s at 24, and 34 s for the slowest on average over
4,000 draws of up to 40 tests inserted anywhere (36 to 37 s at 19 or
20, 31 s at 28). Lot L1 took the suite to 510 tests and some 13 minutes
under race: at 24 the reopen test (38 s) shared a shard with 45 s of
others and the shard timed out; the sums per shard of a `-test.v` run are
83 s for the slowest of 24, 56 s of 32 and 46 s of 48 (48 shards).

The BSD, illumos and Solaris guests of `e2e-cross.yml` run one test binary
per package under a 5-minute `-test.timeout`, the alarm a hang panics on
(`scripts/ci/run-test-binaries.sh`). Whole, this suite took 272 to 301 s
on NetBSD 10.1 and 268 s on OpenBSD 7.9, and timed out on NetBSD in 19
runs of 55 (#701): `scripts/ci/test-binaries.sh` cuts it in two runs,
`-test.run=^TestA` and `-test.skip=^TestA`, each under that cap, which
stays 5 minutes. Measured with `-test.v` on NetBSD, `^TestA` held 163 s
of the 298 and the rest 135; `TestTheStartHoldsNoMoreOfTheTailThanItsBudget`
took 18 s there (2 s on a Linux workstation) and
`TestHealthWarnsBeforeTheSnapshotLimit` 13 s, settling its cuts after each
of some 150 writes of 40 bytes: it writes 200 bytes now, some 30 writes.

`consensus_bench_test.go`, `loopturn_bench_test.go`,
`streamcommit_bench_test.go` and `turnencoding_bench_test.go` are
gazelle-excluded and compiled only into `consensus_bench_test` (rule 12),
with `zzbenchmdkeep_internal_test.go`: each uses the package's production
code and none of the suite's test files, so that target needs no other
source, and it must stay so; the two bench files of #912 also compile alone
on the commits the A/B lane copies them onto, and the stream's of #920
builds on the generator's helpers, which no base has. Under `go test` it joins the package's binary, where its generator
returns at once unless `-run` names it and its benchmarks run only under
`-bench`. The fdatasyncs are timed through `fileLog.timedSync`, which only
the lane sets. Its numbers are a host's, never a budget (D15): the verdicts
on D16's targets they rest on are ADR 0152's amendment of 2026-11-11.

## Do NOT

- Hand the machine a session command the apply's table did not admit, or
  decide it anywhere but on the apply goroutine: `applySession` folds every
  `EntrySessionCommand` into `n.sessions` (raft's `SessionTable`) and hands
  the machine, as an `EntryCommand` of the command alone, only one of a
  sequence its session has not applied; an opening, a copy and a refusal
  are answered and applied nowhere. The table is the machine's companion:
  a cut records it at the applied index (`cut`, on that goroutine), a
  restore takes the snapshot's with the machine (`restoreFrom`), a start
  folds the session commands the tail holds through the index a durable
  machine resumes from (`sessionsAt` — `readTail` drops a command's
  payload only, never a session command's), and an offline import folds
  the tail it replays (`replayObserved`). A copy the leader answers at or
  below its commit (a forward's answer carries it) is the committed one,
  answered once this node applied it with its value while `results` holds
  it, nil otherwise (`appendedSession`); answered OUTCOME_UNKNOWN, the
  blind retry would loop (#918,
  `TestASessionCommandIsAppliedOnceThroughRetriesSnapshotsAndRestarts`;
  the fault schedule is raft's `TestBlindSessionRetriesAreAppliedOnce`).
- Let the event loop wait on storage or a socket (D5b).
- Propose a stream's records concurrently, or hand its `OUTCOME_UNKNOWN`
  back without the token: concurrent proposals, forwarded from a follower,
  may reach the leader out of order, so `Append` proposes the next record
  once the previous is applied; and only the proposal knows where it was
  appended, which `Propose` does not return on an error (`submitProposal`,
  `proposeRecord`, #832,
  `TestATimedOutAppendCarriesTheTokenWaitAppliedResolves`).
- Retry a failed sync: the node stops (D4).
- Return a snapshot's STORAGE_FAILED without stopping the node: every cut
  ends in `cutFailed` (on its trigger, coalesced, requested by a peer, saved,
  aside or on the apply goroutine), and an install whose `Commit` fails it
  stops the node before it answers the leader. A requested cut written on the apply goroutine and an
  install used to drop it, and the node kept voting, acknowledging and
  appending on a disk that had failed an fsync (#404,
  `TestARequestedCutWhoseSyncFailsStopsTheNode`,
  `TestAnInstallWhoseSyncFailsStopsTheNode`).
- Truncate a hole before every segment is classified (R8-02, R9-03).
- Fix a rule of `filelog.go`'s framing, batch protocol or recovery without
  fixing it in `internal/kernel/fs/seglog` too: the kernel primitive is its
  extraction (ADR 0230, #820), and the two hold the same rules until the log
  is migrated onto it.
- Serve a log recovery read without syncing it first: a process killed
  between a batch's write and its fdatasync leaves the batch in the page
  cache, and a same-boot restart would acknowledge it from there.
  `syncAtOpen` fdatasyncs every segment and syncs the log, data and
  snapshot directories before anything is trusted (#414,
  `TestRecoverySyncsWhatItTrustsBeforeServing`).
- Return a sync that failed at open without the STORAGE_FAILED markers. The
  kernel reports a failed write-back once, to the first descriptor that
  syncs (errseq): the open that saw it failed with no marker, and the next
  one in the same boot synced clean and trusted pages the disk had refused.
  `syncFailedAtOpen` writes them first, boot-scoped one first, for a
  segment's, the log, data or snapshot directory's, or a zeroed torn tail's
  sync, and `noteUnmarked` covers a device that refuses both (#637,
  `TestASyncThatFailsAtOpenRefusesTheSameBootRestart`,
  `TestAnUnmarkedSyncFailureAtOpenRefusesAnyLaterOpenInTheProcess`). Nor
  write them for a failure that is no sync's: a read at open, or a
  directory that cannot be opened to be synced (a descriptor table full,
  `syncRan`), consumes no write-back error, and a marker would refuse every
  start until the reboot (`TestAReadThatFailsAtOpenWritesNoMarker`,
  `TestADirectoryThatCannotBeOpenedToSyncWritesNoMarker`). A recovery that
  fails closes the segments it opened
  (`TestAFailedRecoveryClosesTheSegmentsItOpened`).
- Hold the log in memory to recover it: every segment read whole and kept,
  with an 88-byte record per record pointing into them, took one to three
  times the log in heap until `recover` returned, and a node whose log grew
  while its compaction stalled was OOM-killed at every restart, `Inspect`
  and WipeAndRejoin with it. `scanSegments` reads one segment at a time
  into the same buffer (`scanBufs`), a sealed one up to its seal and the
  rest of a file only for a hole (`segRead`); only the last segment keeps
  its bytes and a 40-byte `scanRec` per record, and replay sizes the index
  once (#630, `TestReopeningTheLogHoldsOneSegmentAtATime`,
  `TestASealedSegmentIsReadUpToItsSeal`, `FuzzScanSegment`). Nor parse
  bytes past `segRead.n`: they are the previous segment's, and
  `segRead.record` reads what `parseRecord` judges first.
- Keep a segment's hard states past its scan when it is not the last: a
  follower writes one at nearly every Ready, and a `scanRec` and a copied
  payload for each kept 0.5 to 0.9 times the log in heap until `recover`
  returned. The next segment's checkpoint sets the hard state again
  (`applyCheckpoint`), so an earlier segment keeps its checkpoint, decoded
  (`scanned.cp`), and every record but its hard states and commits
  (`replayed`); the last one's hard states are read back from its bytes
  (`payloadAt`). Nor judge the batch sequence or the layouts on the records
  kept: `batchSeq` and `scanned.note` judge every record read, and the
  first break, then the first unknown layout, are refused in log order, as
  before (#660, `TestReopeningAFollowersLogDoesNotHoldItsHardStates`,
  `TestAnEarlierSegmentIsJudgedOnEveryRecordItHeld`).
- Read the tail past the snapshot whole, or hand apply every committed
  entry: `readTail` read every entry with its payload, raft's first Ready
  handed them all to apply, and so did every Ready of a follower slower to
  apply than its leader. A node needed several times its log in heap to
  start, and a slow follower held everything it was behind by until it was
  OOM-killed (#663, #664). `readTail` reads `MaxBatchBytes` at a time into
  one slice raft keeps as its log, a quarter of room past it, and past
  `RecentEntriesBytes` drops the payloads of the oldest committed commands
  (`StartState.Evicted`; every other kind keeps its own, which `NewRaft`
  applies). Raft hands apply `MaxApplyLagBytes` at most past what the
  apply goroutine holds (`SetApplyLag`, from `handleReady`), drops the
  payloads of committed entries past `RecentEntriesBytes` whether handed or
  not, and hands those by index (`ReadyValue.ApplyRead`): `applyRead`
  reads them back on the apply goroutine, a batch at a time within both
  bounds, in order, past what a restore covers, and stops the node when
  the log cannot give back what it holds committed. Nothing is handed in
  memory behind a read, and a batch leaves the apply lag once the machine
  applied it, by the bytes it was handed. Nor admit a command while raft
  holds committed entries back or a read is pending (`applyOverloaded`):
  the bytes apply holds no longer measure the gap between commit and
  applied, and a follower's forwards grew it with no bound. The apply
  goroutine wakes the loop once it has room (`applyMoved`, `awaitApply`)
  (`TestTheStartHoldsNoMoreOfTheTailThanItsBudget`,
  `TestAFollowerSlowToApplyHoldsNoMoreThanMaxApplyLagBytes`,
  `TestALeaderSlowToApplyStillRefusesForwardsPastMaxApplyLagBytes`,
  `TestAMachineThatDropsItsPayloadsLeavesNoApplyLag`,
  `TestADurableMachineResumesInsideTheTailReadBack`).
- Read the log whole in an offline operation, or from its first entry
  where the newest snapshot answers: `Recover` read the configuration in
  force at the index it keeps from the log's first entry, then the cluster
  version past the snapshot twice, each in one `Entries` call with no byte
  bound, about three times the log in heap, and a survivor whose compaction
  had stalled was OOM-killed at every rerun on the host where it starts
  (#700). `inForceAt` reads both in one pass, `scanLog` handing it
  `offlineBatchBytes` and `offlineBatchEntries` at a time into one reused
  slice, from the snapshot's metadata and the entries after it when the log
  holds the snapshot's index under its term, else from the log's first
  entry as before; `planRecover` reads it once and hands the version down
  to `appendForced`. Count what a reader holds with `fileLog.afterEntries`,
  not a sampled heap (`TestRecoverHoldsOneBatchOfTheLogAtATime`,
  `TestTheHistoryInForceIsReadPastTheSnapshot`).
- Read synced entries one pread of a header and one of a record at a time:
  past a batch's sync every read of its entries goes to the segment, and a
  1 MiB fetch of 256-byte entries was 8 192 syscalls and as many
  allocations (#913). `readRun` reads a run of one segment — each
  record's extent bounded by the next entry's offset or its table's `end`,
  at most `rangeReadBytes`, cut where the least payload those extents
  allow passes `maxBytes` (records between entries count as payload, so a
  read may stop short of `maxBytes`, never past it) — with ONE pread into
  one buffer, parsed in place: each entry's `Data` aliases it, capped at
  its length (`entryOf`), and a record that does not parse, or names
  another index, is LOG_CORRUPT at its own offset. `readEntry` stays the
  single-entry read, header first, for an entry with no extent
  (`TestEntriesReadASyncedRunOfOneSegmentInOnePread`,
  `TestEntriesReadOnePreadPerSegment`,
  `TestADamagedRecordInsideARunIsCorruptAtItsOwnOffset`,
  `TestAnEntryReadFromARunDoesNotReachIntoTheNext`, and in the alloc lane
  `TestEntriesOfASyncedRunAllocateTheBufferAndTheSlice`; `BENCH.md`).
- Copy what `Entries` returns, or let a store write over it: the returned
  entries own their `Data` (`LogReader.Entries`), valid after the call
  whatever the store appends, truncates or compacts, so `fetch` and
  `readBack` keep them as read, one allocation a run where they cloned
  each entry again, and `MemoryLog.Entries` hands out copies as the file
  log hands out what it read fresh. An entry kept holds the buffer of the
  read that returned it (#1110,
  `TestEntriesDataSurvivesTheStoresLaterWrites`,
  `TestTheMemoryLogsEntriesAreCopies`).
- Copy a received frame twice, or hand `Raft.Step` bytes the caller writes
  again: `deliver` copies the frame once, out of the transport's reused
  buffer, and that copy is the caller's gift Step keeps, `appendNew`
  aliasing the entries' `Data` into it; the simulator, which keeps the
  sender's entries, copies each delivery on its side. A follower's append
  of 64 entries cost its payloads 65 allocations, now the frame's copy and
  the entry slice (#1110, in the alloc lane
  `TestAFollowerStepKeepsTheFramesPayloads`).
- Keep a slot per retained entry: one `slot{seg, off, term, mem,
  length}`, 40 bytes, from `first` to the last index, held the retained
  log's index in heap at about a tenth of the log with 256-byte entries,
  outside `MemoryBudget`, and `compactPrefixAt` cloned it at every
  compaction (#1111). The index is `filelog_index.go`: a `segIndex` per
  segment, the offsets of its retained entries over `recAlign` in a
  `[]uint32` (32 GiB a segment at most, `maxIndexedOffset`; past it replay
  quarantines and a sync stops the log) with its first index and an upper
  bound of its last record's end; the term runs, one `termRun` per change
  of term, which `Term` searches; and the unsynced batch's entries in
  `mem`, the log's tail, which `relocate` moves to the tables once synced,
  the last record of an index the retained one. A compaction drops whole
  tables and reslices the one its point falls in, a truncation cuts the
  tables, runs and tail; a table left for another segment is clipped to
  its length once. `MemoryBudget` counts `MaxLogBytes / minRecordBytes *
  indexEntryBytes`, and `indexBytes` reports what the index holds
  (`TestTheIndexHoldsFourBytesAnEntry`: 1 048 576 entries of 256 B on
  64 KiB segments in 4.6 bytes an entry, under 5 MiB, where slots took
  40 MiB; `TestTermAgreesWithTheMemoryLogAcrossElections`;
  `TestMemoryBudgetCountsTheIndex`; in the alloc lane
  `TestACompactionThroughASegmentBoundaryCopiesNoEntries`, 0 allocations).
  Nor make `termLocked`, `markDurable`, `applyCompaction`,
  `applyCompactRecord` or `applyTruncate` stop inlining: `kit gen` holds
  the inline set of the base and refuses a generation that loses one, so
  their bodies call one helper of the index each.
  Until #1616 is settled, `(*Node).refusesStart` no longer inlines since
  #1582: a branch cut before #1582 regenerates with
  `kit gen -base origin/main`, or `-base MERGE_HEAD` during a merge.
- Sample a heap peak in the package's own process: the tests before it
  leave hundreds of MiB live, and the collector lets a share of that grow
  in garbage on top of what is measured.
  `TestTheStartHoldsNoMoreOfTheTailThanItsBudget` measures in a child
  process of the test binary (`startInAChild`); in the package's process it
  sampled 60 to 87 MiB over a 600 MiB baseline on every CI runner, whatever
  the start held.
- Compact the store past its end without the term: it holds no entry to read
  it from, and a node restarted with no table votes on that term. The engine
  passes it (`storeReq.compactTerm`, `compactLog`), the file log refuses a
  compaction past its end without one, and `noTableBase` never takes a term
  of 0 above index 0 (#415,
  `TestACompactionPastTheEndRecordsTheTermItIsGiven`,
  `TestANoTableBaseNeverTakesATermOfZero`, and through the driver
  `TestClusterSnapshotInstallsOnALaggingNode`).
- Seal a segment again in recovery: a durable seal only needs the next
  segment published (`publishNext`, review H2).
- Restore a snapshot the machine has applied past, or install one whose
  freshness was not checked again after the transfer (review H3).
- Move raft onto an install it committed past while the machine restored
  it, or onto any install on a leader: `InstallSnapshot` ignores both, or
  the engine state of the entries committed past the snapshot is rolled
  back and carried by the next cut — a node with a table evicts the
  payloads it committed, so they cannot be replayed (#416,
  `TestAnInstallBelowTheCommitLeavesTheEngineStateAlone`). A node with no
  table installs below its commit and replays them: it evicts no payload
  past its base until then, even under a `DurableStateMachine` the start
  resumed past it, whose install of the leader's older snapshot ran the
  cluster version from before a raise it had applied (#720,
  `TestANoTableDurableFollowerKeepsTheRaiseThroughAnOlderInstall`).
- Sync once per queued Ready: every request the storage actor takes is
  staged, then synced ONCE, then completed in order, so no `AfterSync`
  leaves before the sync that covers it; a group of commit-only Readys is
  not synced, its record rides the next sync (#558,
  `TestABacklogOfWritesIsSyncedAsOneGroup`). Nor sync a group that writes
  nothing once every earlier write is synced: its acknowledgements vouch
  for durable writes, and a follower draining a backlog paid one Sync per
  heartbeat or resent append it answered (#654,
  `TestAGroupOfAcknowledgementsAloneIsNotSynced`).
- Probe a replicating peer whose heartbeat answer reports holding the
  oldest append in flight: its acknowledgement is only late, and the probe
  resent a window it held (#560, `TestASlowAcknowledgementIsNotALostAppend`).
  Nor one that reports holding less, on that answer alone: on a link
  narrower than one batch per heartbeat interval the append is still
  crossing, and the copies took the link (#767). Raft probes behind the
  window with an empty append, whose refusal finds a lost one.
- Write, sync, rename or remove a file of the data directory past its
  fault seam: the log, the snapshot store, the stamp, the markers and the
  offline operations go through the `diskFS` their `dataDir` holds
  (`disk.go`), or `TestEveryFaultPoint` never reaches the new write. Nor
  add a hook of the log's own for a test's moment of a write: the
  `fill`, `duringSync`, `afterSeal`, `syncFileAtOpen` and `syncDirAtOpen`
  hooks were each one scenario's; a test reads the moment off the
  operations the shim sees (`onBatchSync`, `useShim`, #1113).
- Hold `mu` across a batch's write and fdatasync: writers serialise on
  `wmu`, readers must not wait for the disk (review L6).
- Write a batch's end record before the rest of the batch is durable: a
  power cut during one fdatasync may persist the end record's page without
  an earlier one's, and recovery quarantines a valid end after a hole.
  `writeBatch` syncs the body, then writes and syncs the end record (#417,
  `TestTheEndRecordIsWrittenOnceTheRestOfItsBatchIsDurable`).
- Bound a read of the store by the event loop's commit: the loop commits a
  suffix it truncated and appended in memory before the storage actor
  rewrote it, and an install moves the commit before the store. A reader
  stops at what the store holds as committed — its own `HardState().Commit`,
  or `logApplied`, the last entry applied from the log — never at the loop's
  commit alone (#400, `TestReadCommittedNeverReadsASuffixTheStoreHasNotRewritten`),
  and never at the store's commit alone, which trails an entry Propose
  already answered (`TestReadCommittedReturnsAnAppliedEntryAtOnce`).
- Truncate for `TruncateAndStaySilent` before the silence condition is
  durable, or persist a term below one a crashed run already wrote: a rerun
  reads a log whose dropped records no longer name their term (#418,
  `TestARerunOfTruncateAndStaySilentKeepsTheDroppedTerm`).
- Restore a snapshot without answering the proposals it covers: applied1
  never runs at their indexes and `sweepWaiters` answers only above the
  commit. `answerCovered` answers them OUTCOME_UNKNOWN and releases their
  pending bytes (#419, `TestARestoredSnapshotAnswersTheProposalsItCovers`).
- Wait for a proposal's answer on `p.done` and the context alone: a submit
  racing a stop can land in `propc` after the loop drained it for the last
  time. `awaitProposal` also waits for `loopDone` (#420,
  `TestAProposeThatRacesAStopIsAnswered`).
- Run generation 1 on a node's own `InitialTiming`: the founding entry
  carries the contract `Bootstrap` proposed, and it rules once committed
  (`commitFounding`); a snapshot's contract is adopted at an equal generation
  (#421, `TestTheFoundingContractRules`).
- Answer a pinned snapshot's `Remove` with STORAGE_FAILED, or a failed
  unlink or directory sync with anything else: `retain` stops the node on
  the second (D4) and only logs the first, a transfer in flight (#422,
  `TestRemovingAPinnedSnapshotIsNotAStorageFailure`,
  `TestARetentionWhoseRemoveFailsStopsTheNode`).
- Convert a length read off the wire or the disk to `int` before bounding
  it: on 32 bits it turns negative and passes the bound (#422,
  `TestReadChunkRefusesALengthAboveTheLimit`, run by `test-386`). Nor add
  to it as an int, nor make a buffer of an int64 size an int may not hold:
  near 2^31 the sum wraps negative, and the bound passes or make panics.
  A torn log tail stopped every open, a member's frame the node, and an
  offer's chunk size the node verifying the snapshot (#630,
  `TestARecordOfLength2To31IsAHole`,
  `TestReadFrameRefusesALengthThatWrapsOn32Bits`,
  `TestASegmentAnIntDoesNotHoldIsRefusedOn32Bits`,
  `TestASnapshotChunkAnIntDoesNotHoldIsRefused`).
- Keep `Recover`'s index at a persisted commit below the log's base: the
  forced entry cannot be appended there, and every rerun failed the same
  way. `adoptedPastTheBase` adopts from the base, and refuses with a reason
  when nothing records the chain there (#422,
  `TestRecoverAdoptsPastABaseAboveThePersistedCommit`).
- Resume a spool across an empty chunk: the writer never emits one, and a
  region of zeros reads as a run of them (#422,
  `TestASpoolResumesBeforeARegionOfZeros`).
- Create a directory of the data directory without `mkdirDurable`, or put
  the data directory on NFS: Linux emulates its `flock` with POSIX locks,
  which one process does not exclude from itself (#422, ADR 0152).
- Take a JOIN answer from an unpinned peer (`JoinConfig.Pins`, review M4),
  or admit a key two members share (review M5).
- Admit at the JOIN, once the cluster is at protocol 3, the key of a member
  removed or whose pin was denied, under any new id: one key, one id for
  the cluster's whole life. A host back over a removed member's key file
  led under a new id, and every node whose configuration still listed the
  removed member under that key refused it as leader, a stale voter as a
  joiner (#648, `TestAJoinOnARemovedMembersKeyIsRefusedOnceTheProtocolIsRaised`;
  raft's `checkRetiredKeyRefused`). Nor keep a retired key below the raise
  (`TestBelowProtocol3ARemovedMembersKeyIsAdmittedAsBefore`), drop the
  retired keys at a `Recover` or a `RestoreSnapshot`
  (`TestRecoverKeepsTheRetiredKeysOfAHistoryAtProtocol3`,
  `TestARestoredSnapshotKeepsItsRetiredKeys`) or at an install
  (`TestANodeThatInstallsASnapshotRefusesItsRetiredKeys`), or read them
  anywhere but the JOIN and raft's `addLearner`: a retired key never cuts a
  live member, and the transport's admission stays M5's.
- Extend the JOIN of `laneJoin` in place: a member that predates a field
  reads it as part of the address. A joiner announcing its
  `MaxSnapshotBytes` uses `laneJoinV2` (`joinVersion2`, the limit, then the
  old JOIN) and, when the member ends that connection unanswered — closed
  or reset, never a deadline — sends the same JOIN on `laneJoin`; one of
  another version is refused, never read as one this build knows. The
  learner records the limit, and `Health` reports `SnapshotBytes`,
  `SnapshotLimit` and `HealthSnapshotNearLimit` from four fifths of it
  (R2-30, #556, `TestTCPJoinAnnouncesItsSnapshotLimit`,
  `TestTCPJoinFallsBackOnAMemberThatPredatesTheLane`,
  `TestHealthWarnsBeforeTheSnapshotLimit`).
- Leave the term of the last entry out of `Inspect`: the survivor of a
  `Recover` is the highest `(LastTerm, Last)`, and a longer log or a higher
  vote term chose one whose tail no majority held (#534,
  `TestInspectReportsTheTermOfTheLastEntry`). Nor report the log's tail
  when an interrupted install's snapshot lies inside the log under another
  term: the start and `Recover` drop that tail, and the rule chose a
  survivor whose stale tail was as long. `keptLast` reports the snapshot
  `interruptedInstall` finishes, read only when the newest one lies where
  an interrupted install leaves it (`unfinishedInstall`): forgejo
  inspects at every start (#746,
  `TestInspectRanksAnInterruptedInstallInsideTheLogByItsSnapshot`). Nor
  take a snapshot at term 0, a cut's before #544, for an interrupted
  install: the start sets it aside, and `Recover` dropped the log for a
  position with no term; `interruptedInstall` skips it (`termless`,
  `TestATermZeroSnapshotInsideTheLogIsSetAsideByInspectAndRecover`).
- Cut `Recover`'s log back to the commit the survivor persisted: that commit
  lags the cluster's, and the entries past it may be writes the old cluster
  acknowledged. `adoptedEnd` keeps every entry whose `BodySum` and
  `ChainSum` verify from the chain at that commit and cuts at the first
  broken link; the audit line reports how many were adopted. The price,
  stated in ADR 0152 D17: an entry refused `ENTRY_SUPERSEDED` may be applied
  in the new history, a duplicate and never a loss (#399,
  `TestRecoverAdoptsTheVerifiedSuffixPastThePersistedCommit`,
  `TestRecoverCutsTheSuffixAtTheFirstBrokenLink`).
- Write `Recover`'s forced entry before `STOP-RECOVER` is durable, or remove
  the marker before the new stamp is: between the two writes the directory
  holds the new members' configuration under the old cluster's stamp, and
  it started in the old cluster (#405). A rerun to the same cluster resumes
  from the index the marker kept, never from `adoptedEnd` over a log ending
  in the interrupted forced entry, which would read the new members as the
  old voters and ask for no fence (`TestAnInterruptedRecoverRefusesAStartAndResumes`,
  `TestARecoverInterruptedAfterItsStampIsCompleted`).
- Report a refused transfer as done on the node's own view that the target
  leads: a deposed leader that has not heard its successor still names
  itself. `confirmLeader` makes the view a fact with a barrier first.
- Fill a cut's metadata from the engine state standing now: `metaAt`
  reads `raft.EngineAt(idx)`, the timing, cluster version and alarm the
  committed entries through the cut left. An engine entry commits ahead of
  the applied index, and a snapshot carrying it named a contract its
  installer never applied (#402, `TestACutCarriesTheEngineStateAtItsIndex`).
- Publish a snapshot without `retain` after it: a cut and an install both
  keep the two newest (D7, R6-02). An install used to skip it and left three
  until the node's next cut (#304, `TestAnInstallKeepsTheTwoNewestSnapshots`).
- Dial a sender link (control or data lane) without `boundUnacknowledged`,
  or drop the batch a reused connection failed: a link quiet since a
  partition keeps taking small writes into a stream the kernel retransmits
  under exponential backoff, and an election waited 15 s for it
  (`TestTCPFrameOnALinkThatDiedQuietlyIsDelivered`). Nor keep writing on
  one whose peer stayed silent for the read-silence bound (`retire`,
  `silent`): where the platform has no kernel bound, the BSDs and illumos,
  nothing else sees that stream (#1116). The snapshot and JOIN lanes stay
  unbounded: a receiver writing a snapshot may stop reading.
- Drop a snapshot trigger that falls while a cut is in flight: D7 coalesces
  it (`snapState.pending`, `cutPending`), and the cut is made once the one in
  flight is written. Dropped, a node that applied nothing more kept its tail
  uncut and its log uncompacted (#375, `TestACoalescedCutIsMade`). A write
  that fails clears the coalesced trigger with the in-flight flag
  (`TestAFailedCutClearsTheCoalescedTrigger`), and a `SaveSnapshot` asks
  for the one coalesced while it waited for the apply goroutine (#604,
  `TestATriggerCoalescedDuringASaveIsAsked`).
- Let a stopped node of a memory-network test hear what the cluster sent
  while it was down: the network keeps those frames and delivers them at the
  restart, which catches the node up by appends where the test meant an
  install. Isolate it before it stops (#374,
  `TestInstallResumesAfterACrashAtPublication`).
- Note a compact record in replay and apply it only once the replay is
  done: a compaction past the log's end moves its start past it, and the
  entry appended next — the state of every node that caught up by an
  install, a `RestoreSnapshot` that took a write — read as out of sequence
  and quarantined a sound disk at the next restart. `applyCompactRecord`
  applies it where it stands, as `compactPrefixAt` did (#516,
  `TestAnAppendAfterACompactionPastTheEndSurvivesARestart`,
  `TestAnInstalledNodeRestartsAfterAppending`).
- Release from the apply lag only the head of a batch a
  `BatchingStateMachine` applies: `queueApply` counts every entry, and the
  bytes of entries 2..n stayed counted until every proposal was refused
  OVERLOADED (#514, `TestBatchingMachineReleasesApplyLag`).
- End the TCP accept loop on anything but its listener's close: one EMFILE
  left the node sending and never receiving again. A failed Accept waits a
  backoff from 5 ms to 1 s (#518, `TestTCPAcceptSurvivesATransientFailure`).
- Ship a snapshot of another lineage, or below a Recover's kept index, or
  install one that does not continue the node's own: the entries Recover
  kept are applied under the predecessor's token on every node, and a node
  admitted afterwards learns the kept index from the snapshot it installs
  (`adoptLineage`, durable before the restore), never from an append —
  raft sends a snapshot to a peer below the kept index. It applied them
  under the new identity, and the state built on the token diverged (#507,
  `TestTheEntriesRecoverKeepsHaveOneTokenOnEveryNode`,
  `TestAnOfferOfAnotherLineageIsRefused`).
- Keep the silence condition across `Recover`: a silent node never
  campaigns (raft's `promotable`), and a survivor left silent would be the
  one voter of its new history and never be elected (#524,
  `TestRecoverEndsTheSilence`; the election side,
  `TestASilentNodeIsNeverElected`).
- End a silence under the leader of the node's own SilentTerm before the
  node holds that leader's commit, or on an append it refused: that leader
  committed the entries the truncation dropped with the node's own
  acknowledgements, one batch past the truncation point committed an entry
  of its term, and the node voted again without them (#636,
  `TestASilentNodeVotesAgainOnlyWithTheWritesItAcknowledged`; the
  liveness half, the silent node caught up across batches it never
  acknowledges, `TestASilentNodeRejoinsUnderItsLeaderWithTheWritesItAcknowledged`).
  That commit is fixed once the rest of the condition holds: chasing the
  commit each append carries, the node gained one batch per heartbeat
  answer and stayed silent for as long as writes outran it (#766,
  `TestASilentNodeRejoinsUnderItsLeaderDuringSustainedWrites`). Nor
  leave it in replicate at a leader that held it there before it went
  down: its window, full, was sent only empty appends, and with no
  unreachable report reaching the leader, as over the memory transport,
  it stayed silent for as long as that leader led (#774, raft's
  `followSilentReport`). Nor leave a silent node that holds the leader's
  whole log waiting for a write: its truncation point lies past that log,
  and in a cluster that wrote nothing it stayed silent for good (#787,
  raft's `feedSilence` and `lowerSilence`). Nor once a restart on the
  leader's snapshot raised that point past the leader's no-op: the
  transfer that covers it feeds the node once more (#795, raft's
  `SnapshotDone`).
- End a silence on disk before the entries that meet its condition are: raft
  judged it on the append's entries, in memory, and said so in the same
  Ready, and `endSilence` removed SILENT on the loop before the storage
  actor synced them. A crash during that fdatasync restarted a voter whose
  log stopped at the truncation point, elected at the leader's next failure
  over the writes it had acknowledged. Raft now ends the silence once
  `StorageDone` reports the log durable through the commit that met the
  condition, and the driver removes SILENT in the Ready after (#684,
  `TestTheEndOfASilenceIsDurableOnlyAfterTheEntriesThatEndIt`).
- Hand the storage actor a truncation that lowers a silence's point before
  that point is on disk: raft lowered it in memory only and the driver
  persisted only the end of a silence, so a node restarted once the
  truncation was durable, before the commit reached it, came back on the
  old point with a log that no longer reached it, and stayed silent in a
  cluster that wrote nothing (#793). `reportNotices` writes
  `ReadyValue.SilenceLowered` to SILENT on the loop before `handleOne`
  queues the write (`fileLog.lowerSilence`: the same record, the term
  kept, only lower, never written back once removed;
  `TestALoweredSilencePointIsOnDiskBeforeItsTruncation`,
  `TestALoweredSilenceKeepsItsRecordsForm`). Nor finish at a start an
  install a crash interrupted over a log that held the snapshot's index
  under another term without lowering SILENT past the snapshot first: raft
  lowers it on the install's Ready (#792), which the crash never reached,
  and the start dropped that log under the old point. `finishInstall`
  lowers it before the log changes, over that log only
  (`TestAnInterruptedInstallLowersTheSilencePointBeforeTheLog`).
- Turn a joining stamp into a member's on raft's commit alone: it moves
  when an append is accepted, in memory, and `checkAdmission` wrote the
  stamp on the loop in the turn that handed the storage actor the entries
  that admit the node, before they were written. A crash during their sync
  restarted a member with an empty configuration, which admitted no peer
  and never sent a JOIN again, and every raise was refused while it stayed
  listed. The admission is judged at the commit bounded by `Stable`, at
  each Ready and each storage completion (#695,
  `TestAJoinerBecomesAMemberOnDiskOnlyOnceTheEntriesThatAdmitItAreDurable`).
- Promote a joiner before it holds its admission: raft's `promote` judged
  the learner's acknowledged progress against the commit alone, and a
  joiner heard once at match 0 was made a voter while its stamp, still
  joining, refused every vote; the leader's failure left three voters of
  four with no leader. `promote` now waits for the learner's
  acknowledgement of the configuration that admitted it, which leaves
  after the sync that covers it, and a heartbeat answer probes again a
  learner whose first probe its transport dropped before the `JOIN` answer
  admitted the leader, so a quiet cluster still feeds it (#722,
  `TestAPromotionWaitsForTheJoinerToHoldItsAdmission`,
  `TestAPromotionRetriedFromTheJoinWaitsForTheAdmission`,
  `TestAStaleVoterIsNotLeftWithNoKnownPeer`).
- Leave a silent voter that hears no leader with no way to reach one: it
  never campaigns, so it never sent the PreVote a leader record answers. A
  founder down while a member was admitted and made leader, then truncated
  by `TruncateAndStaySilent`, came back over a configuration that does not
  list that leader, its transport refused it, and it never ended its
  silence while that leader led. Raft's question of #639 is asked by every
  node `promotable` excludes (#718,
  `TestTheSilentFounderRejoinsALeaderAdmittedWhileItWasDown`).
- Take `TruncateAndStaySilent` on a member's directory when the truncated
  log and the snapshots would name no member: a founder damaged at its
  founding entry before any cut started silent over an empty
  configuration, asked no member, admitted none, and stayed silent for
  good under a leader that still lists it. `truncateAndStaySilent` refuses
  it `RECOVER_REFUSED` naming `WipeAndRejoin` before anything is written
  (`truncationKeepsMembers`, #723,
  `TestTheTruncationThatLeavesNoConfigurationIsRefused`). Nor judge what
  the truncation keeps record by record: the reopen drops the whole batch
  the damage tears, and a founder's founding entry shares its batch with
  its hard state, a joiner's with the log it replayed from index 1;
  `reopenKeeps` cuts each segment as the reopen does (#745,
  `TestATruncationThatTearsTheFoundingBatchIsRefused`,
  `TestATruncationThatTearsAJoinersFirstBatchIsRefused`). Nor damage the
  founding entry, or its batch, to silence a victim in a test: the memory
  double admits every sender, and such a victim rejoined only there
  (`silenceByDamage`).
- Take `TruncateAndStaySilent` back to a configuration whose other members
  have all left since: a founder that acknowledged the replacement of every
  other founder, which #603's guard therefore let through, restarted silent
  over the founding configuration, asked and admitted only removed members
  and never voted again. `truncationStrands` reads the configuration
  entries still readable past the cut, as `logMaxTerm` reads the terms,
  follows the log as the replay applies it (`truncationConfs`), and refuses
  `RECOVER_REFUSED` naming `WipeAndRejoin`, `Promote` and `Remove` when the
  newest configuration lists none of the kept one's other members under
  the key it pins; at best: what the damage took is not known, and is not
  refused (#758, `TestATruncationBackToMembersAllRemovedSinceIsRefused`,
  `TestTheStrandingTruncationIsJudgedOnTheLogsNewestConfiguration`).
- Take a member's `TruncateAndStaySilent` on its log alone, or blind: the
  log holds no change committed while the node was down, and B, removed a
  few milliseconds after V's crash, inside the vote window #764's guard
  still judges V in, left V silent over {A, B, V} for good. `liveRefusal`
  asks every other member the configurations read name (`peers`) through
  `QuarantineOptions.Ask`, judges the newest answer as `stranded` judges
  the log's, and refuses `RECOVER_REFUSED`, the log and SILENT untouched
  (only the audit line is written), when it lists none of the kept members, no longer lists the node, or when no
  member answers; `ClearQuarantine`, which gives no `Ask`, refuses a
  member's exit (#763, the owner's option (c),
  `TestATruncationBackToMembersRemovedWhileTheNodeWasDownIsRefused`,
  `TestATruncationNoLiveMemberAnswersIsRefused`,
  `TestTheNewestLiveConfigurationIsJudged`). A test whose subject is not
  the asking stands in for the live members with `askingAnswer` once their
  links are cut or they are down, and asks through the victim's own end
  of the network otherwise (`askingFrom`).
- Serve `laneMembership` to anyone but a member on its pinned key and
  slot, or read its answer without the member's pin, its certificate's
  slot, and the member listed under that key: the configuration decides a
  truncation. Nor bound its answer by `MaxControlFrameBytes`: it lists
  every retired ID, and past 64 KiB every live member's answer was refused
  as if none ran; it is written and read under `MaxFrameBytes`
  (`serveMembership`, `AskMembership`,
  `TestAMembersConfigurationIsReadOverTCPByAMemberOnly`). A member built
  before the lane ends the connection unanswered, as for `laneJoinV2`,
  and the asker counts it as one that did not answer: no raft frame
  changed, and `ProtocolMax` stays.
- Refuse a JOIN on a held slot when the member holding it is the requester
  itself — id, incarnation, slot and key all equal: a joiner restarted
  before anything reached its log admits the members only from a JOIN
  answer, and was locked out for good. `alreadyJoined` answers it and
  proposes nothing (#533, `TestAJoinerRestartedBeforeItsFirstInstallRejoins`).
- Drop the answer to a forward because this node's term moved since, nor
  leave unanswered a forward that reaches its leader after that leader's
  term moved: the submission id correlates both, and the sweep answered
  OUTCOME_UNKNOWN for an entry the leader had refused OVERLOADED or
  NOT_LEADER, or had committed. `TestApplyLagBackpressure`'s blocked apply
  makes the leader hand over after the maximum election timeout (#554), and
  its forward met the change of term under load; it now sends again,
  through the leader of the moment, a forward refused NOT_LEADER, and never
  takes OUTCOME_UNKNOWN (raft's `stepTerm`, #1440,
  `TestAForwardAnsweredAcrossAChangeOfTermIsResolved`,
  `TestAForwardReachingALeaderThatMovedOnIsRefusedNotLeader`), and checks
  that no node applies a forward refused under the backpressure. That
  answer is not liveness alone: it carries the forward's term, never the
  receiver's later one (raft's `handleForward`, D5, D9 (b), R1-18). At the
  receiver's term it raised the forwarder's past the live-leader refusal,
  the forwarder then granted a vote of that term, and a lease read on the
  leader it had just acknowledged could miss a committed write (the safety
  review of #1457; raft's `TestAForwardAnswerNeverRaisesTheForwardersTerm`,
  `TestALeaseHoldsAcrossALateForwardAnswer`). The class is closed in raft
  at its source (#1472): every answer stays at its request's term, R1-18's
  refusal of an older append or heartbeat and a deposed leader's read
  refusal included, and a later term is taken only from the refusal of
  one's own request, by the leader of that append or heartbeat, within a
  heartbeat interval, and by the pre-candidate of that PreVote, both at the
  refuser's term (`LogTerm`), so one PreVote round readmits the stuck
  member whatever its gap. That rule is protocol version 5 (`ProtocolMax`,
  `FlagProtocol5` on `FlagNoLease`'s bit, the same value, so a `switch`
  naming both does not compile): a node of 5 refuses an older append or
  heartbeat of a leader of a previous release, which reads `Term` alone, at
  the term after its request's, which that leader steps down at, never at
  its own term, which it read as contact and was never deposed by
  CheckQuorum, nor at the refuser's, which raised a node that had moved
  on, and the raise to 5 waits for every member to announce it, which
  `Status.Versions` reports (raft's `answerOlderTerm`, `refuseOlderLeader`,
  `stepLaterAnswer`, `TestALeaseHoldsAcrossALateAppendAnswer`,
  `TestAStuckMemberIsReadmittedAfterItsLeaderStepsDown`,
  `TestAFailedTransferLeavesNoMemberOut`,
  `TestARollingUpgradeTo5ReopensEveryGate`,
  `TestAMixedClusterWritesAgainAfterAFailure`). During a rolling upgrade a
  member of 5 ahead of a leader of 4 deposes it within a heartbeat
  interval, as R1-18 always did, so the gate (`failure_tolerance >= 1`)
  reopens within an election timeout one term ahead; several terms ahead,
  the nodes of 4 climb to that member's term about one election timeout a
  term, writes stopped meanwhile with nobody failing (9.98 s ten terms
  ahead, 16.4 s when the leader then fails), within raft's `gapBound`
  (ADR 0152, the amendment of 2026-11-16). The class between two nodes of
  4 stays open until one of them runs this release. The driver filters no term before `Step` and needs nothing
  more.
- Hand the step function a forward window shorter than the transport's
  resend window, or take that window for the safety. Raft keeps the answer
  it gave a forward for `ForwardWindow` and answers a copy within it from
  the table (#1482), and the node passes twice the resend window its
  transport states (`forwardWindow`, the `resendWindower` capability,
  `TestTheForwardWindowIsTwiceTheTransportsResendWindow`). The TCP
  transport's is 4 × `WriteTimeout` + `HandshakeTimeout` + the kernel's
  bound, 11 s under the defaults: `sendBatch` writes a batch at most three
  times — on the link, on the link dialled again after a write that
  failed, on the back link — each write under `WriteTimeout` and the dial
  under `HandshakeTimeout`; the back link's write first waits for its
  lock, which another write holds for a `WriteTimeout` at most; and the
  bytes of a write that returned reach the peer within the bound
  `boundUnacknowledged` sets, `WriteTimeout` on Linux, rounded up to the
  second on macOS and Windows, none on the BSDs and illumos, where
  `WriteTimeout` stands for it (`unackedLeg`, review Q3). The doubling is
  for what no timeout bounds on the receiving node, its reader, its inbox
  and its loop; the step function's clock covers a node that did not run.
  That window counts this node's configuration, a peer's timeouts being
  unknown here, and a sender's running time: a sender stopped mid-batch
  resumes past its deadline and writes the batch again, and the copy came
  25.1 s after its original at the defaults (the safety review of #1482,
  D1; `TestAStalledSendersLateCopyIsAppendedOnce`, below). None of that is
  the safety: raft's fence (`fwdFence`) never handles a copy again,
  whatever its delay, after a restart of the receiving node too, and a
  copy past the window is neither proposed nor answered, its forwarder
  answering `OUTCOME_UNKNOWN` if it still waits. A restarted node handles
  no forward of a term up to its durable term at start: forwards sent to
  a leader that restarted are answered by nobody until the next election.
  That rule rests on `forward`, which stamps the term and the leader of
  one status, so a forward to a node always carries a term that node led
  (raft's guide; a refusal can leave before its term is durable, so the
  timing of an answer is not what holds). Every forward the fence turns
  away, neither proposed nor answered, is counted,
  `consensus_forwards_dropped_total` by reason (`copy`, `restarted`,
  `evicted`); a forward of a term above its receiver's, which no honest
  member sends, is dropped before the fence by raft's term rule
  (`stepLaterAnswer`, #1472) and counted nowhere. The runs its fence marks are
  `consensus_forward_runs`, and the answers its table forgot at its bound
  before their window ended are `consensus_forward_answers_forgotten_total`
  (`observeForwards`, `TestTheForwardDropsArePublishedByReason`); past
  4 096 runs in one term
  the fence keeps every mark of that term, and only past 65 536 marks of
  the current term (runs per lane: about 32 768 restarts when each run
  forwards on both lanes) does the least recent mark of the node holding
  the most go, that node's new runs waiting for the next term, which the
  reason `evicted` shows. Restarts spread over several nodes fenced each
  of them in turn under a leader that stays, so the step function's
  leader hands its leadership over at that last resort, once a term at
  most, to a voter that holds the commit and was heard (raft's guide,
  #1540, recommended option (a), awaiting the owner's confirmation); a
  leader alone, with no such voter, or whose transfer failed, leaves them
  fenced until the next election. The last resorts are
  `consensus_forward_last_resorts_total`, by action: `transfer`, or
  `none`, which counts a last resort that started no transfer: no eligible
  voter, a transfer already under way (this one's included), or one that
  failed this term. `none` climbing while `transfer` stays at 0 in the
  term means no last-resort transfer started, which does not say that no
  voter could take over: check for a transfer already under way, an
  operator's included, and for a voter that is up to date and eligible. A
  transfer of the operator's clears the fence.
  Another transport states no window and gets the step function's
  default, 22 s. No forward is dropped for room: at the step function's
  bound (2^20 answers kept, raft's guide) the oldest answer is forgotten,
  and a copy of it is fenced, the forwarder's sweep answering
  `OUTCOME_UNKNOWN` if it still waits. `TestAStalledSendersLateCopyIsAppendedOnce`
  (Linux, 16 s, in the package's suite) runs a real TCP transport at both
  ends and a real step function at the receiver: the sender, this test
  binary run again under `KITSUNIUM_CONSENSUS_STALL_ROLE`, which it never
  passes on and which spawns nothing, is stopped mid-write by `SIGSTOP`
  for 14 s, past the receiver's window of 12 s (`WriteTimeout` 1 s), and
  its copy is not appended again (red on #1482's first fix: appended
  twice); a schedule that delivers no copy skips, naming what it saw.
- Forward a JOIN from a node that would answer it only once it applied the
  `AddLearner` itself: a learner still waiting for its snapshot held it for
  its whole deadline and answered OUTCOME_UNKNOWN although the leader had
  committed it. Only the leader and a voter level with it (`joinServes`:
  a voter that may vote, holds a table, its apply not held back and within
  `joinApplyLag` entries of its commit and of the leader's last index)
  answer; any other node refuses NOT_LEADER at once, before the rate, the
  slot and the authorizer, its reason naming the leader when it knows one
  and its address when it knows that too (`joinElsewhere`,
  `notLeaderJoinReason`), and both transports try that leader next, each
  target once, at most `joinFollows` leaders followed (`joinQueue`,
  `leaderOfJoinRefusal`; no frame change) (#1422,
  `TestAJoinThroughALearnerAwaitingItsSnapshotIsRefusedNotLeaderAtOnce`,
  `TestATCPJoinerFollowsTheLeaderANotLeaderRefusalNames`,
  `TestAJoinThroughALevelVoterIsForwarded`). A voter that knows no last
  index of its leader — a leader of protocol 3 or below sends none, and no
  heartbeat of the term carried one yet — cannot tell how far behind it is
  and is not level: it refuses too (#1447,
  `TestAJoinThroughAVoterThatDoesNotKnowTheLeadersLastIndexIsRefusedNotLeader`).
- Remove the snapshot a node with no table holds before its replacement
  is published, or an installed copy that did not restore on such a node:
  its members are read from that metadata, and a node left none admitted
  nobody at its next start. A start with nothing naming the members is
  refused SNAPSHOT_CORRUPT (#526,
  `TestANodeWithNoTableKeepsItsMembersThroughAFailedReplacement`,
  `TestANodeWithNothingNamingItsMembersIsRefused`).
- Skip a snapshot of a version or codec this build does not know: a
  Restore refused VERSION_UNSUPPORTED, an offer of an unknown metadata
  version or codec, stop the node (D18), and a start over one is refused.
  A snapshot is decoded with the codec its metadata names (#513, #512,
  `TestASnapshotOfAnUnknownFormatStopsTheNode`,
  `TestASnapshotIsReadWithTheCodecItWasWrittenWith`). zstd is a product's
  `SnapshotCodec`, `third-party/transform.Zstd`, which this module cannot
  link: a follower that does not link it stops on a leader's zstd snapshot
  (#917, `TestAFollowerThatDoesNotLinkTheLeadersCodecStops`, the leader's
  codec flate under the name `"zstd"`), and one that does installs it
  (`third-party/transform`'s `TestAClusterInstallsAZstdSnapshot`).
- Refuse at the transport, unjudged, an offer whose metadata does not
  decode for its version, or skip such a `.meta` as one that rotted: the
  stop of #513 and #640 runs only on a metadata that decodes, and the
  release of protocol 2, offered #659's version 3, left replication
  without a word while its leader offered it again at every probe (#665).
  `refuseOffer` hands such an offer to the node with its term
  (`undecodableBinder`), which stops VERSION_UNSUPPORTED when it comes from
  its leader in its term and refuses NOT_LEADER otherwise
  (`TestAnOfferOfAMetadataVersionThisBuildCannotReadStopsTheNode`). A
  `.meta` of a version this build does not know whose trailing CRC-32C
  holds, what a newer build wrote, refuses the store's open, and so the
  data directory's, before anything is removed, and a listing reports it;
  one whose sum fails rotted and is skipped (`newerMetas`, `newerMeta`,
  `TestAMetaOfAVersionThisBuildCannotReadRefusesTheOpen`).
- Offer a snapshot at cluster version 3 to a peer heard in the term whose
  last message announced no protocol 3: a release of protocol 2 cannot
  decode its version 3 metadata and does not stop on it (#665). The
  leader withholds it, says so once per snapshot, and offers it once the
  peer announces 3 (`unannounced`, raft's `StatProtocol3`,
  `TestALeaderWithholdsAVersion3SnapshotFromAPeerOfProtocol2`).
- Take a snapshot's `ClusterVersion` without comparing it with
  `ProtocolMax`. Once the log is compacted past a raise, the snapshot is
  all that carries it: a node rolled back started or installed it and ran
  at a version whose formats it cannot read back. `knownClusterVersion`
  refuses it VERSION_UNSUPPORTED in `snapshotCodec` (a start, an offer) and
  `restoreCodec` (`RestoreSnapshot`, `OpenSnapshot`, `ImportObserved`), and
  raft flags it at `NewRaft`, `CheckOffer` and `InstallSnapshot` (#640,
  `TestANodeRefusesToStartOnASnapshotAboveItsProtocol`,
  `TestAnOfferOfASnapshotAboveTheProtocolStopsTheNode`,
  `TestTheOfflineReadersRefuseASnapshotAboveTheProtocol`). Nor skip a
  snapshot `verifySnapshotFile` refuses VERSION_UNSUPPORTED as if it failed
  its checksums: `interruptedInstall` did, and Recover planned from the
  older log below an install above the protocol and wrote a new history
  from it (#640, `TestRecoverRefusesAnInterruptedInstallAboveTheProtocol`).
  Nor skip one it cannot read, STORAGE_FAILED: a start keeps such a
  snapshot published (`ownFailure`) and restored it once the disk read
  again, dropping the forced entry and every write of the new history.
  `interruptedInstall` refuses it, as Inspect then does, and a read of a
  `.meta` or of the chunks that fails for any reason but a stream cut short
  is STORAGE_FAILED, never SNAPSHOT_CORRUPT (`chunkReadFailed`, #789,
  `TestRecoverRefusesAnInterruptedInstallItCannotRead`,
  `TestAChunkStreamThatCannotBeReadIsAStorageFailure`).
- Stream again a snapshot a peer refused SNAPSHOT_CORRUPT without reading
  it back: `sentCorrupt` verifies the sender's copy and replaces one that
  fails (#525, `TestALeaderReplacesASnapshotItsPeerFindsCorrupt`).
- Let `Recover` name a voter other than the survivor: a member `Init` only
  prepared cannot vote before a leader admits it, so the forced
  configuration that needed its vote never elected a leader, and two
  survivors naming each other recovered two histories into one identity.
  `checkRecoverMembers` refuses it RECOVER_REFUSED; the others enter as
  learners (R4-04, #642, `TestRecoverRefusesAMemberInitPreparedAsAVoter`,
  `TestTwoSurvivorsNamingEachOtherAVoterAreRefused`). `RestoreSnapshot`
  keeps every voter it is given: it runs on every node it names
  (`TestARestoreOnEveryNodeWithTheSameMembersElects`).
- Excuse an old voter from its fence because the new members list it, or
  accept beside the survivor a member under an old member's or a retired
  ID: two survivors that each named the other a LEARNER were both accepted,
  neither fenced, and ran two histories under one identity. `checkFenced`
  asks a receipt for every old voter but the survivor, and
  `checkOldMembers` refuses any old or retired ID beside it (R1-17, #691,
  `TestRecoverRefusesAnOldMemberBesideTheSurvivor`,
  `TestCheckOldMembersRefusesAnyOldOrRetiredID`).
- Judge the members of a `Recover` or a `RestoreSnapshot` one line at a
  time: the survivor's ID passes every per-line check, and listed twice
  under two keys it was a voter counted twice toward a quorum and two keys
  admitted as one node, or, its learner line first, a survivor that never
  campaigned. `sharedID` refuses a repeated ID before anything is written,
  as `checkFounders` does at `Bootstrap` (review of #693,
  `TestRecoverAndRestoreRefuseTwoMembersUnderOneID`).
- Remove anything in `WipeAndRejoin` before `STOP-WIPE` is durable, the
  stamp before the stores' removal is synced, or `STOP-WIPE` before the
  stamp and the other markers are durably gone: cut between the log and
  the stamp, the wipe left a member stamp over an empty log, and the node
  restarted as the same voter with no term, no vote and no entry, then
  lost acknowledged writes; `Init` handed back the old pair. While the
  marker is there the open skips recovery, the start and every offline
  write but the wipe are refused, and the wipe run again completes (#690,
  `TestAnInterruptedWipeRefusesTheStartUntilItIsRunAgain`,
  `TestAWipeCutAtEveryStepIsSafe`).
- Plan `Recover` from the log's bounds alone: an install a crash
  interrupted after its publication left the snapshot past the log, and
  the forced entry written after the short log was erased at the next
  start. `planKept` keeps the snapshot's index and `writeRecover` finishes
  the install before STOP-RECOVER (#506,
  `TestRecoverFinishesAnInterruptedInstall`).
- Publish a cut over `MaxSnapshotBytes` (or the smallest a member
  announces): no node could restore it, and a rolling restart left the
  cluster with no table and no leader. The chunk writer refuses it
  SNAPSHOT_TOO_LARGE, and a log still whole from index 1 is replayed when
  no snapshot restores (#512, `TestNoSnapshotPastMaxSnapshotBytesIsPublished`,
  `TestALogFromIndexOneIsReplayedWhenNoSnapshotRestores`).
- Leave a `.tmp` a failed zero-fill wrote, or start a cut again right after
  one that failed without a storage failure: on a full disk the first held
  every free byte, the second filled the disk again at every applied batch.
  `abandonTmp` removes it; `cutFailed` waits one second, doubling to a
  minute (#520, `TestAFailedZeroFillLeavesNoPartialSegment`,
  `TestAFailedCutWaitsBeforeTheNext`).
- Refuse an open because fallocate is missing, or preallocate a segment
  any other way than at its full size. `DataDirOptions.Preallocate =
  PreallocateFallocate` is probed at open (`resolvePreallocate`, a 4 KiB
  `fallocate-probe.tmp` reserved and removed, after the markers and before
  recovery): a filesystem that answers EOPNOTSUPP, or a platform other than
  Linux, opens in `PreallocateZeroFill` and logs one line, through the log
  of the node the `DataDir` serves (`fileLog.bindWarn`, the log having no
  logger of its own). A fallocated segment occupies its whole size as a
  zero-filled one does, so `space.go`'s accounting holds, and an unwritten
  extent reads as zeros, the hole recovery already classifies (#922,
  `TestAFilesystemWithoutFallocateOpensTheLogInZeroFill`,
  `TestAFallocatedLogRecoversAsAZeroFilledOne`).
- Refuse an open because `pwritev2(2)` or `RWF_DSYNC` is missing, or make
  a batch durable at any other points than its two. `DataDirOptions.SyncPath
  = SyncRWFDsync` writes each of a batch's two parts with one `pwritev2`
  flagged `RWF_DSYNC` instead of `pwrite` then `fdatasync`, the end record
  still written once the rest is durable (#417). It is probed at open
  (`resolveSyncPath`, one byte written to `rwfdsync-probe.tmp` and removed,
  after the markers and before recovery): a kernel that answers ENOSYS,
  EOPNOTSUPP or EINVAL, an architecture whose `pwritev2` number the package
  does not know, or a platform other than Linux opens in `SyncFdatasync` and
  logs one line through `fileLog.bindWarn`; a write the kernel refuses that
  way after the probe falls back to `pwrite` then `fdatasync`. `SyncRWFDsync`
  is the default nowhere until `TestDMCryptSyncPathBench`'s gate is met on
  the device (`BENCH.md`; #923, `TestAKernelWithoutRWFDsyncOpensTheLogInFdatasync`,
  `TestAnRWFDsyncLogRecoversAsAnFdatasyncOne`).
- Let the log grow past `MaxLogBytes` less `LogReserveBytes`, or the
  filesystem under `LogReserveBytes`, without the no-space alarm:
  `guardSpace` proposes it at each tick and each completed write, the node
  refuses its own commands NO_SPACE from the moment it finds its disk short
  (`refuseShort`: on a slow runner the commands queued behind the alarm
  took the log past `MaxLogBytes`), raft refuses every command NO_SPACE
  while the alarm stands, and `SnapshotEveryBytes` cuts. A full disk used to stop every node
  on STORAGE_FAILED at the same rotation (#515,
  `TestALogPastItsQuotaRaisesNoSpaceAndRefusesWrites`).
- Keep `SnapshotTrailing` entries behind the compaction point once the
  log has no room for them, or accept a quota whose headroom over
  `LogReserveBytes` is two segments or less. Counted whatever their size,
  4 096 entries of 256 KiB outweighed the 768 MiB the recommended quota
  leaves: nothing was compacted before the no-space alarm, and no
  `SaveSnapshot` compacted anything under it, for good. A headroom of one
  segment was filled at the open, of two at every rotation (#696).
  `trailingKept` keeps none once the disk is short or the log half way to
  the alarm, the log still back to the older snapshot (R6-02);
  `refuseCeilings` judges the headroom by the shipped log's `segmentBytes`
  (`TestAHeadroomOfTwoSegmentsOrLessIsRefused`,
  `TestTheTrailingWindowYieldsToTheLogQuota`,
  `TestTheRepairOfAShortLogCompactsPastTheTrailingWindow`). A headroom
  under twice `SnapshotEveryBytes` and two segments may still reach the
  alarm under steady large entries; it is repaired online.
- Compact only what the step function still holds: after a restart its
  base is the newest snapshot, the log still back to the older one less the
  trailing window (R6-02), and the first cut compacts through a point at or
  below that base. Raft answered it with nothing, and a node restarted
  between every two of its cuts grew its log to the alarm, which refused
  every write of the cluster (#741). Raft names the point in
  `ReadyValue.Compact` and the storage actor compacts the store through it,
  the term read from its own entry; another store's `CompactPrefix` is not
  asked below its first index (`compactLog`,
  `TestANodeRestartedBetweenItsCutsStillCompactsItsLog`).
- Start the byte trigger from 0, or zero it for a cut that published
  nothing: a `DurableStateMachine` resumes past entries the start never
  hands to apply, and one restarted before each `SnapshotEveryBytes` never
  cut on bytes, its log grown to the alarm; a failed cut left the trigger
  a whole interval to wait. `readTail` sums the payload of the entries the
  start resumes past into `sinceBytes`, before any is dropped, and a cut
  that publishes nothing gives back what it took (`giveSinceBytes`, #744,
  `TestADurableNodeRestartedBeforeEachByteCutStillCuts`,
  `TestOneDurableVoterRestartedOnThatRhythmKeepsTheClusterWriting`,
  `TestACutThatPublishesNothingGivesBackTheBytesItTook`).
- Hand raft a caller's buffer: `Propose` copies its payload. The leader
  keeps the entry and resends it while a peer lags, and a caller that
  reused its buffer changed it under its body sum: every follower refused
  it (#508, `TestAMajorityRefusingTheChainDeposesTheLeader` in `raft/`).
- Number a read with a counter that restarts at 1: a leader may still hold
  a read of the previous incarnation, unconfirmed, and answer it later, at
  the commit index from before a write acknowledged since. `nextID` gives
  reads the forwards' random epoch (#510,
  `TestARestartedFollowersReadIsNeverAnsweredForItsPredecessor`).
- Overwrite a waiter: a second position learned at an index already waited
  on — the new leader hands out first the indexes the old one's tail held —
  keeps the later term's waiter and answers the other OUTCOME_UNKNOWN, its
  pending bytes released (`displace`, #517,
  `TestAppendedNeverOrphansAWaiterAtTheSameIndex`).
- Read a proposal's stage to answer a cancelled caller: the hand-off is a
  compare-and-swap. The caller abandons an unsent proposal
  (`stageAbandoned`) or the loop claims it (`claimed`) before raft or the
  leader sees it; read without the swap, a proposal answered ctx.Err() was
  appended from propc afterwards (#519,
  `TestAProposeCancelledWhileQueuedIsNeverAppended`).
- Report a token applied on its index alone: `WaitApplied` compares the
  term of the entry applied there (`appliedAs`). Recover adopts a suffix
  past the survivor's persisted commit that may hold another term than the
  write the old cluster acknowledged, and a token of the predecessor whose
  term cannot be read any more is LINEAGE_MISMATCH (#509,
  `TestWaitAppliedComparesTheTermRecoverKept`).
- Write entry 1 committed at `Bootstrap`: it contacts no peer, and entry 1
  carries the founder's own `InitialTiming`, so founders given different
  timings each committed their own entry 1 at (1, 1), Log Matching broken
  by construction; the odd one refused every leader's chain for good, the
  cluster one failure from no commit, and three timings never committed
  anything. `writeFoundingEntry` leaves it uncommitted, the first leader
  commits its own, and raft's `replacesFounding` has a founder holding
  another one take it (#698, `TestBootstrapLeavesEntry1Uncommitted`,
  `TestAFounderWithAnotherTimingTakesTheCommittedEntry1`,
  `TestFoundersWithThreeTimingsCommitOneEntry1`). A founder given another
  member list never takes the leader's entry 1: raft names the divergence
  once a leader that committed past it shows its own (`foundingContradicted`),
  and the node stops `BOOTSTRAP_REFUSED`; left uncommitted, it refused every
  leader's chain for good, with nothing said (#698's review,
  `TestAFounderOfAnotherMemberListStopsOnceTheOthersCommit`). A data directory founded
  before holds its own entry 1 committed: raft names the divergence once a
  leader that committed past entry 1 shows another one
  (`ReadyValue.Diverged`), and `stopOnDivergence` stops the node
  `BOOTSTRAP_REFUSED`, `LOG_CORRUPT` past index 1.
- Write the founding contract raw: `foundingTiming` completes and refuses
  `InitialTiming` as NewNode does, so the contract that rules every node is
  the one NewNode validated (#523,
  `TestTheFoundingContractIsTheOneNewNodeValidates`,
  `TestAFoundingContractWithoutItsMinimumRulesEveryNode`).
- Cut a denied member before its DenyPin commits, or deny the pin of the
  last voter a quorum needs: over TCP the entry then waited forever for the
  acknowledgement the transport refused (#530,
  `TestTCPDenyPinNeverCutsTheLastQuorum`; raft's `denyPin` and `admitted`).
- Take a log record whose crc holds but whose version this build does not
  write for a hole, or skip a record kind it does not know or a hard state
  of another length: a newer build wrote them, synced, and a rollback
  zeroed them as a torn tail — acknowledged entries and a cast vote lost.
  `unknownVersionAt` and `checkLayouts` refuse the open VERSION_UNSUPPORTED
  before any tail is classified or trimmed — a record of an unknown kind in
  an unfinished last batch was trimmed with the tear — and change nothing
  (D18, #511, `TestALogANewerBuildWroteStopsTheOpen`).
- Keep a receive spool once an offer of another id is accepted, or past a
  reopen when it is not the newest, or read a spool whole to resume it: an
  abandoned transfer left up to a whole snapshot on the data disk for good,
  and a resume held the spool in memory on the event loop. `Create` sweeps
  every spool no sink writes to and reads one chunk at a time
  (`alignedOffsetAt`), the chunk size an offer names clamped to what a
  chunk header can name (`maxEncodedChunk`); a short stream releases its
  sink (#527, `TestAnOrphanSpoolIsRemoved`,
  `TestAResumeReadsItsSpoolInBoundedMemory`,
  `TestAResumeBoundsTheChunkSizeAnOfferNames`).
- Leave published a snapshot that failed to restore for a reason of its own
  once an older one restored and continues the log, or answer held for a
  snapshot past the applied index: the leader probed past it, the append
  was refused and the offer came again for as long as it stayed the
  leader's newest (#528, `TestASnapshotThatDidNotRestoreIsUnpublished`,
  `TestAHeldSnapshotPastTheAppliedIndexIsReplaced`). Nor unpublish one that
  failed on this node's disk or a limit lowered since, or before
  `finishInstall` accepted the fallback: it may restore at the next start,
  and a log compacted to it starts from nothing else
  (`TestASnapshotOverALoweredLimitStaysPublished`,
  `TestNoSnapshotIsUnpublishedBeforeItsFallbackContinuesTheLog`).
- Refuse with LOG_CORRUPT a start whose fallback base does not continue the
  log: the gap is the newest snapshot's failure to restore, and a log
  compacted to an install has no older snapshot to fall back on. The start
  refuses with the newest's reason — SNAPSHOT_TOO_LARGE under a limit
  lowered since, STORAGE_FAILED, SNAPSHOT_CORRUPT — and LOG_CORRUPT sent an
  operator to rebuild a sound log (#574, `fallbackGap`,
  `TestAnInstallOverALoweredLimitIsTheRefusal`).
- End a streamed snapshot's pin on its own index: caught up is the peer's
  match at the last index. A snapshot cut at the last index — an idle
  leader's, one cut on request — ended its pin at the first tick after its
  stream, before the peer answered, and the cuts of the writes that
  followed compacted past the entry it needed next (#588, `watchPins`,
  `TestAStreamedSnapshotPinsCompactionUntilThePeerCatchesUp`).
- Write a test whose setup needs a node to be offered a snapshot as a
  wait for the leader's log to pass a fixed index: a cut in flight when the
  next fell due coalesces them, the two snapshots kept can lie far apart and
  the log, compacted to the older, stops short of it with the writes done.
  Wait for the log to start past the stopped node's end
  (`compactedPastItsEnd`, #588), and read that end only once the stopped
  node hears nothing: the memory network queues what is sent to a stopped
  node and delivers it at its restart, so the appends its leader went on
  sending it brought it back past the end read, it caught up by appends,
  and the snapshot the test waited for never came — one run in about two
  thousand, when the leader's cuts stalled near the start of its log
  (`stopHearing`, #1547). A test whose leader must keep its
  leadership cuts the restarted node off from the other followers, which it
  would grant a PreVote, and runs on `steadyTiming`: testTimingFast's
  100 ms CheckQuorum window stepped a leader down on a loaded run
  (`restartHearingOnly`, #588). A setup on disk proposes to whichever node
  leads (`proposeOnDisk`): a leader whose own fdatasync stalls past the
  maximum election timeout hands its leadership over (#554, #587).
- Hand a held snapshot stream its release with a bare channel send: the
  stream waits for it only while its context lives, and a leader that lost
  its leadership stops its streams (#547), so the send had no taker and the
  test blocked until the binary's timeout —
  `TestATransferInFlightPinsCompaction`, on `testTimingFast` and with the
  restarted node granting any PreVote, once in a few hundred `-race` runs
  (#598). `releaseHeld` bounds the send and says why nobody took it; that
  test runs on `steadyTiming` behind `restartHearingOnly`, as its siblings.
- Run a timing contract whose `ElectionTimeoutMin` is not well above the
  disk's fdatasync latency: a campaign is a durable term and vote on the
  candidate and on each voter, a voter's queued behind the sync its storage
  actor is in, so a round costs up to two syncs, and a candidate whose
  timer fires first starts another term. Measured on three nodes over the
  shipped data directory, each sync 200–700 ms, a leader crashed eight
  times: 500 ms–1 s elections stayed leaderless up to 31 s, through 41
  terms; the default 1–2 s at most 4.8 s, and 11.4 s with syncs of
  500 ms–1 s (#598). Keep `ElectionTimeoutMin` above three times the p99
  of `consensus_fsync_latency_seconds`.
  `Preflight` measures that p99 before a node runs, on a stopped node's
  directory or an empty one, and names `InitialTiming.ElectionTimeoutMin`
  when the rule fails; it refuses nothing (D17). Its scratch file is a
  `.tmp` of the log directory, which recovery deletes, and it takes the
  directory's LOCK only where one exists, so an empty directory is left
  as it was (#1117, `TestPreflightMeasuresTheDiskAndLeavesNothingBehind`,
  `TestPreflightNamesAnElectionTimeoutUnderThreeSyncs`,
  `TestPreflightRefusesALockedDirectory`).
- Forward a removal of the leader without moving leadership first: the
  leader refuses to remove itself, and the call failed MEMBERSHIP_INVALID
  on a follower only. `Remove` transfers to this node (or another voter),
  then submits the removal again while the new leader's no-op is pending
  (#529, `TestRemovingTheLeaderFromAFollowerTransfersFirst`).
- Start a transfer to a preferred node at the tick the previous one
  expired, to one not heard within `ElectionTimeoutMin`, or always to the
  first of `PreferredLeaders`: a transfer refuses every proposal, admin
  included, so a preferred node that died before taking over kept every
  write and its own `Remove` refused for as long as the leader led.
  `watchPreferred` waits a pause after any transfer ended, doubled by each
  earlier one it started in the leadership up to 16 × `ElectionTimeoutMax`,
  and `preferLeader` starts after the last node tried (#662,
  `TestAPreferredNodeLostBeforeTakingOverLeavesTheMajorityWriting`,
  `TestAPreferredNodeThatCannotTakeOverIsTriedAgainOnlyAfterAPause`,
  `TestAPreferredNodeThatCannotTakeOverYieldsToTheNextOne`).
- Campaign on a `TimeoutNow` after handing the leadership over for a stuck
  apply, before the apply moves: the node still acknowledges, and its
  successor's watch of `PreferredLeaders` transferred straight back to it,
  which led about 99 % of the time with every write refused `OVERLOADED`.
  `watchProgress` remembers the hand-over across the change of role
  (`ceded`), raft declines the `TimeoutNow` (`SetApplyStalled`) until
  `watchApplied` sees the applied index move or reach the commit, and
  `declineNoted` logs it. Nor decline on a follower's own stalled apply
  alone: a stuck leader then ran expiring transfers, refusing proposals
  `NOT_LEADER`, against every other stuck voter (`TestApplyLagBackpressure`).
  Nor hand over again to the voter whose hand-off expired when another can
  take it: the node that handed over first kept a second stuck node leading
  (#674, `mostCaughtUpVoter`,
  `TestAStuckPreferredLeaderIsNotHandedLeadershipBack`,
  `TestANodeThatHandedOverForAStuckApplyDeclinesATransferBack`,
  `TestALeaderWithAStuckApplyHandsOverPastAVoterAlsoStuck`).
- Start the watch of `PreferredLeaders` at the first tick of a leadership a
  transfer handed over: a `Remove` of the preferred leader, submitted on it,
  moves leadership away and submits the removal again while the new no-op
  is pending (#529), and the watch handed leadership back before that, so
  the removal failed `MEMBERSHIP_INVALID` at every attempt.
  `leadershipChanged` pauses the watch for `handOffWindow` maximum election
  timeouts, the window `removeAfterTransfer` submits for, when raft's
  `HandedBy` names the leader whose `TimeoutNow` won the term; an election
  starts with no pause (#676,
  `TestRemovingAPreferredLeaderOnItselfIsNotUndoneByTheWatch`,
  `TestRemovingAPreferredLeaderFromAFollowerIsNotUndoneByTheWatch`,
  `TestAPreferredNodeHandedOverByATransferLeadsAgainAfterTheWindow`).
- Hand the leadership off to one voter only, or start a local transfer
  while raft still runs another: a voter that handed over for a stuck apply
  declines every transfer (#674), and only it knows, so a `Remove` of the
  leader submitted on it, whose hand-off went to that voter, the first of
  the configuration on an equal match, failed `MEMBERSHIP_INVALID` at every
  attempt. `handOff` tries the next most caught-up voter, each once while
  the node leads (`handOffTarget`), and `transferLocal` waits out a
  transfer to another voter still under way: raft starts none while one
  runs, and the wait for the voter that declined ends a tick before raft's
  deadline (#681,
  `TestRemovingTheLeaderOnItselfHandsOverPastAVoterThatDeclines`,
  `TestALocalTransferWaitsOutTheOneUnderWay`).
- Bound a hand-off try by `InitialTiming`, or by anything but the maximum
  election timeout of the contract raft runs on: `InitialTiming` is
  proposed at Bootstrap only, raft's transfer lasts the committed
  contract's `ElectionTimeoutMax` (`startTransfer`), and under a longer
  contract every try past the first expired while it waited out the
  transfer to the voter before, so the `Remove` of the leader submitted on
  it failed `NOT_LEADER` at every attempt again. `handOff` reads the bound
  from raft's status with the target, so a try's wait in `transferLocal`
  for the previous try's transfer is at most a tick, the gap between the
  two deadlines. A transfer started elsewhere, an operator's or the
  preferred-leader watch's, can still hold the first try for up to the
  contract's `ElectionTimeoutMax` (#694,
  `TestRemovingTheLeaderOnItselfHandsOverPastAVoterThatDeclinesUnderALongerContract`,
  `TestRemovingTheLeaderOnItselfHandsOverPastADeadVoterUnderALongerContract`).
- Answer a `Remove` of the leader submitted on it with the `NOT_LEADER` of
  its own hand-off: the `TimeoutNow` makes the target campaign at once, its
  vote request deposes the node, which knows no leader until the winner's
  first append reaches it, and a try that expired in that gap ended the
  hand-off and submitted the removal with no leader to forward it to; a
  try whose transfer raft still ran was refused the same way, raft taking
  no proposal while one runs. Both say nothing was appended (D6), and both
  are the transfer the call made: `removeAfterTransfer` submits again on
  `NOT_LEADER` as on `MEMBERSHIP_CHANGE_PENDING`, each heartbeat within
  `handOffWindow` maximum election timeouts, and a node no voter took over
  from ends on `MEMBERSHIP_INVALID`, a leader refusing its own removal
  (#701, `TestRemovingTheLeaderOnItselfWaitsForTheLeaderItsHandOffElected`).
- Leave a peer's series at their last value once it is no longer published,
  or keep a departed member's certificate in `peerExpiry`: a series is never
  deleted, and "peer unreachable" and "certificate expiring" alerted for a
  member that no longer existed. The gauges read as a quiet peer, a
  departed certificate as never expiring (`departedCertExpiry`) (#532,
  `TestADepartedPeersSeriesAreReset`, `TestAnExLeaderResetsItsPeersSeries`,
  `TestTCPForgetsADepartedPeersCertificate`). The admission set is handed
  to the transport only when it changes (#531,
  `TestAnUnchangedMembershipIsNotRepublished`).
- Leave a series D13 names unpublished: `consensus_peer_rtt_seconds`
  (histogram by peer, one sample per heartbeat round, from raft's
  `PeerStatValue.RTT` and `RTTRound`), `consensus_prevotes_lost_total`
  (from raft's `Status.PreVotesLost`, present at 0 from the first pass, as
  every counter `addTo` keeps) and `consensus_snapshot_pins` with
  `consensus_snapshot_pin_age_seconds` by peer (`observePins`, over
  `n.sending`, the age from `sendPin.since`, the offer, kept once the
  stream ends; an ended pin's age reads 0) were absent, and three alerts of
  D13 could not be written (#914,
  `TestTheD13SeriesArePublishedWithTheirLabels`,
  `TestThePinGaugesCountAndAgeEachPinAndResetOneThatEnded`). The test
  bounds the mean round trip by two overshoots of the host's timers, as
  `timerOvershoot` measures them while the cluster runs, never by a fixed
  tick: each way waits once in the delayed transport, and NetBSD's 100 Hz
  clock made 30 ms injected 42 to 45 ms (#1373).
- Trace a Propose from submission to apply on the follower alone, or set
  `FlagTrace` on a forward before the committed cluster version is 4: the
  span recorded `applied` only, and a forwarded write's leader side was in
  no trace. `submit` hands its span to the proposal, `traceAppended` records
  `appended` at the position and `committed` once `traceReady` sees a Ready's
  commit cover it, before `queueApply` hands the entry on; `forward` writes
  the span's context into the frame at version 4 (`traceForwardFlags`), and
  the leader's `traceForward` opens `consensus.Forward` with that context as
  its parent, takes its position from the answer the Ready sends
  (`traceAnswers`) and ends it at the commit, a lost leadership or a stop
  (`traceEnd`). Every hook is behind a nil span or a nil Tracer, so a node
  with none allocates as before; below version 4 a forward is the layout a
  node of protocol 3 parses (#1115,
  `TestAForwardedProposeIsOneTraceAcrossTheTwoNodes`).
- Report a follower Ready on its apply alone and say nothing of how far
  its log trails the leader's: a node 50 000 entries behind on a slow disk
  answered Ready, and the only lag series were the leader's per peer.
  `Health` reports, on a node that does not lead,
  `ReplicationLagEntries` — the leader's last index as its last heartbeat
  carried it (raft's `Status.LeaderLast`, protocol 4) less the node's
  durable end, which is what the leader's match counts — and
  `LeaderLastAppend`, since the last append with entries (raft's
  `Status.Appended`, negative for none), and `observePeers` publishes
  `consensus_replication_lag_entries`, 0 on the leader. Informative:
  `isReady` does not refuse on it (R2-28). Nor read the lag from the last
  index: entries held in memory behind a stalled fsync are no replication
  (#919, `replicationLag`,
  `TestAFollowerOnASlowDiskReportsItsReplicationLag`).
- Answer `Membership()` on the event loop, or leave a product to poll it
  for a configuration change: each poll was a closure run between protocol
  turns, competing with the heartbeats for the loop whose turn length is
  the lease's drift budget, and `Status` carries no configuration. The
  loop publishes the configuration at the end of each turn that changed it
  (`publishConf`, from `publish`, asking raft's `SameConf` whether the
  configuration in force is the one published, so an unchanged one is
  neither cloned nor stored, #912), `Membership()` reads that copy, and
  `WatchMembership` pushes a clone of it to each watcher under Watch's
  contract — own channel, capacity one, latest value, closed on ctx or the
  loop's end (#915, `TestWatchMembershipDeliversEveryChange`,
  `TestMembershipDoesNotEnterTheLoop`). Read in a turn, it is the
  configuration as the previous turn ended.
- Bound an election in a test by a fixed number of split votes: a split
  is a draw, about one round in a hundred on the memory network, and a
  third round fails a two-round total every ten to twenty runs. Derive
  the bound from the rounds the winner's term counts, each one election
  timeout and a tick, and cap the rounds by the odds of that many splits
  (`electionBound`, `maxRounds`).
- Restore a backup whose tail has not been checked against the chain, or
  read its metadata from anywhere but the export: `RestoreBackup` scans
  every file first — each record's CRC-32C, the export's metadata, every
  entry batch against the chain from the snapshot's `ChainTip` and the
  point the file before ends at, each trailer — and only then rewinds the
  export and hands its snapshot records and the entries to
  `ImportObserved`, which checks the snapshot's digest before it writes. A
  file is header, records, trailer (`backup.go`); an append starts where
  the last file ended, and one the log compacted past is COMPACTED: export
  again (#927, `TestABackupOfAnExportAndTwoAppendsRestoresTheState`,
  `TestABackupWhoseTailBreaksTheChainIsRefusedBeforeAnythingIsWritten`).
- Decode an offline restore with flate when the expected metadata names
  another codec: `OpenSnapshot`, `RestoreSnapshot` and `ImportObserved`
  read the codec `RestoreOptions.Expected` names when the caller gives
  none, and refuse VERSION_UNSUPPORTED one this build does not link (#548,
  `TestTheOfflineReadersUseTheCodecTheMetadataNames`; the whole rolling
  codec change of the issue is `TestARollingSnapshotCodecChangeKeepsALeader`).
- Resume a durable machine past its snapshot without the term of its
  position, or cut, offer, send or restore a snapshot at term 0 above
  index 0: the next start truncated the log, then refused to compact it,
  STORAGE_FAILED at every start of the cutter and of every peer that
  installed it (#544, `TestADurableRestartResumesWithTheAppliedTerm`,
  `TestASnapshotPublishedAtTermZeroIsSetAside`,
  `TestAPeerInstallsTheSnapshotOfADurableLeaderRestarted`).
- Start the step function at the persisted commit under a durable machine
  applied past it, or cut past the step function's commit: a commit-only
  Ready is written lazily (#558), a crash left the machine past the commit
  raft restarted from, and a cut at the applied index recorded, from
  `EngineAt`, the cluster version, contract and alarm of that commit, which
  the node restarted from it ran for good (#707). `NewRaft` takes the
  applied index the log holds as committed (`startCommit`); `stepApplied`
  holds a machine that reports no term at the persisted commit, since only
  the term proves the log holds the entry it applied; and `metaAt` refuses
  a cut past the commit OVERLOADED until the commit reaches it
  (`TestADurableRestartPastItsPersistedCommitCutsTheContractItApplied`,
  `TestADurableRestartPastItsPersistedCommitCutsTheVersionItApplied`,
  `TestACutPastTheCommitTheNodeKnowsWaitsForIt`,
  `TestATermlessDurableMachinePastTheCommitLeavesTheStaleTailUncommitted`).
- Trust a version 1 `.meta` whose id does not name its position, or take
  an acknowledgement past the leader's last index as match: version 1
  carries no checksum, and one bit of `Position.Index` erased the log,
  served unapplied reads and committed writes on the leader's disk alone
  (#546, `TestAMetadataWhosePositionRottedIsNotRestored`, raft's
  `checkMatchBoundedByLastIndex` and its mutation).
- Refuse, skip or write a version 2 `SnapshotMeta`: this release reads it
  (the fields of version 1, then their CRC-32C, `wire`) so that it runs
  beside, or is rolled back under, the release that writes it; the writer
  ships with the cluster version that admits it (#546 phase 2, batch S3 of
  #564; `TestASnapshotMetaOfVersion2IsRestored`).
- Write a format of protocol version 2 before the committed cluster
  version is 2: the version 2 snapshot meta (CRC-32C, #546), the admin
  payload with Origin (#561) and the stamp with AdoptedFrom (#509, the
  meta never carries it) are chosen by the cluster version, and a node of protocol 1 stops on the
  raise instead of meeting them (`TestAVersion2MetaThatRottedIsNotRestored`,
  `TestRecoverBelowProtocol2RecordsNoAdoptedRange`, raft's
  `checkRaiseAnnounced`). Nor one of protocol 3 before it is 3: the admin
  payload and the snapshot meta of version 3, which carry the retired keys,
  and `Recover`'s forced entry of version 3 (#648, raft's
  `checkNothingNewBelowProtocol3` and `TestAMixedClusterRaisesTo3OnceEveryMemberSpeaksIt`).
- Commit an administrative entry with an origin the forwarder wrote, or
  append one as leader without a Warn naming its origin (#561,
  `TestAForwardedRemoveRecordsTheFollowerAsItsOrigin`, raft's
  `checkOriginAuthenticated`).
- Admit a sender at the memory double that its receiver's configuration
  does not list when the test turns the admission model on
  (`MemoryNetwork.admission`): the suites never saw #542 because the double
  admitted everyone (`TestTheMemoryAdmissionModelRefusesAnUnknownSender`).
- Queue a `MemoryTransport.Send` frame after the network's lock that read
  the cut is released: a `Send` that took its destination before an
  `Isolate` queued its frame after the drain of `stopHearing`, and the
  restarted node read entries past the end `stopBehind` returned. The cut
  is read and the frame queued in one section under that lock
  (`MemoryNetwork.enqueue`), which a full lane never holds, since it drops
  (#1564, `TestASendRoutedBeforeACutQueuesNothingAfterTheDrain`). The
  exported double changes behaviour: a `Cut` or `Isolate` that returned
  leaves nothing queued on that link by a `Send` already under way.
- Leave a voter that came back behind a leader its configuration does not
  list with no way to hear it: a follower of a live leader answers its
  PreVote with that leader's committed record, which it admits for
  replication only until its configuration lists or retires it, or four
  maximum election timeouts pass without that leader's contact (#542,
  `TestHuntR4ProveStaleVoterNewLeader`,
  `TestHuntR4ProveStaleVoterReplacementThenFailure`, raft's
  `checkLeaderRecordReplicationOnly`). Counted from the record alone, the
  delay cut a leader still heard, its snapshot stream included, and a
  voter whose install outlasted it never caught up under writes (#618,
  `TestAStaleVoterWhoseInstallOutlastsTheRecordCatchesUp`, raft's
  `checkVouchedLeaderAdmittedWhileHeard`). Behind the commit is judged by
  the PreVote's last term and last index, never its index alone: a voter
  back with an uncommitted tail of an older term, longer than the commit,
  was never sent the record on a quiet cluster (#675, raft's
  `checkLeaderRecordReachesAnOldTail`).
- Gate the leader record on the cluster version: the raise to 2 is refused
  while a member is unheard, and the stale voter the record is for is one
  the leader cannot hear, so a cluster that had not raised never repaired
  (#638, `TestAStaleVoterHearsTheNewLeaderBeforeTheRaise`, raft's
  `checkLeaderRecordFollowsTheAnnouncement`). The record follows the
  PreVote's own `FlagProtocol2`, never an older state of its sender.
- Leave a learner whose configuration does not list the leader with no
  way to hear it: it never campaigns, so it asks the members of its
  configuration for the leader's record with a PreVote it never counts
  (#639, `TestALearnerDownWhileANewLeaderWasAdmittedIsFed`, raft's
  `checkStrandedLearnerAsks`).
- Leave a member that hears its leader but cannot reach it at the address
  its configuration names with no way to learn the committed one: the TCP
  transport answers on the node's own outbound link, and a voter down
  while `UpdateAddress` moved the leader answered its old address for as
  long as it led, out of the quorum. Raft asks the members for the
  leader's record once the transport reports that leader unreachable, and
  the admission set names the record's address under the same key until
  the configuration catches up; the driver logs it
  (`ReadyValue.LeaderAddress`, #724,
  `TestTheVoterThatMissedTheLeadersNewAddressCatchesUp`,
  `TestTheStaleVoterCatchesUpAfterARollingRestartHandsOffToTheMovedNode`).
- Drop a batch the node's own link to a member cannot carry while that
  member's own connection to the node is open: a voter down while
  `UpdateAddress` moved every other member asked nobody and answered
  nobody, out of the quorum for good (#748). `sendBack` writes it on the
  newest connection the member dialled on the lane (`holdBack`), only
  under the key the member authenticated it with, and `watchLink` delivers
  what a link carries as the member `linkPeer` names under the pin and
  the certificate's slot, under the lane's bound. Never skip the dial or
  its report for it: a leader moves an unreachable follower to probe on
  the report (`TestTheVoterDownWhileEveryOtherVoterMovedCatchesUp`,
  `TestTheMovedVoterAndTheStaleVoterElectALeaderWhileTheThirdIsDown`,
  `TestTCPBackLinkCarriesTheAnswerTheDialCannot`,
  `TestTCPBackLinkSpeaksOnlyForThePinnedMember`).
- Trust a predecessor's token by its index above the identity's
  AdoptedFrom once its term can no longer be read: that part of the kept
  range is the suffix Recover adopted past the persisted commit (#509,
  `TestRecoverRecordsWhereTheAdoptedRangeStarts`).
- Write anything, open included, before the STORAGE_FAILED markers of the
  current boot are read: recovery, Recover, Init and
  TruncateAndStaySilent wrote past pages the disk did not hold (#563,
  `TestAnOpenInTheBootOfAStorageFailureWritesNothing`,
  `TestRecoverInTheBootOfAStorageFailureIsRefused`).
- Open a data directory whose boot-scoped marker directory the process
  cannot write: the open refuses CONSENSUS_MISCONFIGURED, and a stop that
  wrote no marker refuses any later open in the process (#562,
  `TestAnUnwritableRuntimeDirIsRefusedAtOpen`,
  `TestAStorageStopRefusesTheSameBootRestart`).
- Write on an outbound lane without a reader on it, or after its key left
  the admission: a write into a link the peer closed cleanly succeeds and
  is lost to the peer's reset (#553, `watchLink`, which since #748 also
  delivers the frames the peer sends back on it), and a fenced key kept
  receiving entries on lanes dialled before `DenyPin` (#551,
  `stillAdmitted`; `TestTCPFrameAfterACleanCloseByTheReceiverIsDelivered`,
  `TestTCPNothingIsSentOnAnOldLaneToAKeyNoLongerAdmitted`).
- Keep one set of callbacks on a transport that several `Node`s share, or
  hand a frame or an offer to a group it does not name: `Bind` ignored its
  group, a second node replaced the first's callbacks and was handed every
  frame of both groups (#925, ADR 0244). `TCPTransport` keeps one binding
  per group (`tcp_groups.go`): `readFrames` routes by the group of the
  frozen header (`frameGroup`, bytes 6 to 13 with the length), a group
  nothing bound is dropped and counted (`unroutedGroup`); a node binds its
  unreachable report and its undecodable judgment under its group
  (`groupBinder`) and streams its group's snapshot through `groupStreamer`,
  group 1 on `laneSnapshot` as before, any other on `laneSnapshotGroup`
  (lane 7; 5 and 6 are ADR 0220's), an unbound group's offer refused
  PEER_REJECTED. A lane that names no group (`laneSnapshot`, the JOIN
  lanes) goes to the only group bound, or with several to group 1
  (`legacyBinding`), never by a guess. A machine runs every group under one
  id, incarnation, slot and key: its second log carries the first's stamp
  (`TestTwoGroupsOnOneTransportElectCommitSnapshotAndInstallIndependently`,
  `TestAnOfferForAnUnboundGroupIsRefusedAndCounted`,
  `TestALaneThatNamesNoGroupIsServedToTheLegacyGroup`).
- Install a JOIN answer in the engine's admission group, or send a snapshot
  whose configuration does not list the leader: the joiner's first older
  configuration cut its leader (#552, `joinGroup`,
  `TestAJoinerKeepsALeaderNewerThanTheConfigurationItReplays`).
- Take a member the JOIN answer and the engine's configuration both list
  from the map's iteration: a joiner replaying a configuration older than
  an `UpdateAddress` dialled the moved member at its old address about 7
  times in 8, and was not fed while that member led. `admittedUnion` keeps
  the newer record, by id and by key — the answer's as of the `AddLearner`
  it answers, each of the engine's as of `ReadyValue.MembershipAt`, which
  raises the leader's record alone (#724), the answer's on a tie — and the
  memory double ranks alike (`membershipSetter`,
  #742, `TestTheUnionOfTwoGroupsKeepsTheNewerRecordOfAMember`,
  `TestAJoinerDialsAMovedLeaderAtItsJoinAnswersAddress`).
- Keep a joiner on the JOIN answer it got first while it hears no leader:
  a leader admitted after that answer was refused at every connection, and
  the joiner was never fed while it led. Raft's `LeaderUnheard` sends the
  JOIN again with the kept configuration (#632, `refreshJoin`,
  `TestAJoinerHearsALeaderAdmittedAfterItsJoinAnswer`); never once the
  admission released the answer (`joinHold`,
  `TestAJoinSentAgainReplacesOnlyAHeldAnswer`), nor over a later explicit
  Join: an answer installs only in the hold's generation its JOIN began in
  (`joinHold.gen`, `TestAJoinSentAgainNeverInstallsOverALaterJoin`).
- Accept a `PeerQueueBytes` below `MaxFrameBytes`, or drop without a word
  a frame larger than the whole queue: `Send` drops it even into an empty
  queue, and an entry under `MaxEntryBytes`, or a lagging follower's
  catch-up batch, never reached a follower while the commit stopped for
  good under the same leader (#669). `validate` refuses the queue below
  the frame bound, an unset one defaults to the larger of 64 MiB and
  `MaxFrameBytes`, and such a frame is counted and logged at the first
  drop and each power of two (`droppedOversized`,
  `TestAPeerQueueBelowTheFrameBoundIsRefused`,
  `TestAFrameAboveThePeerQueueIsCountedAndLogged`).
- Refuse without a word a frame a member announces above the bound its
  lane is read under: a leader whose fetched batch outgrew the follower's
  `MaxFrameBytes` sent it again at every probe, the follower ended each
  connection in silence, and never caught up (#683). The leader now cuts a
  fetched batch by its encoding (raft's `batchLen`); the reader still ends
  the connection, and counts and logs the refusal at the first and each
  power of two (`refusedOversized`,
  `TestAFollowerBehindTheEvictedPayloadsCatchesUpUnderTheTightestFrame`,
  `TestAFrameAboveTheReadBoundIsCountedAndLogged`).
- Read a snapshot offer under `MaxControlFrameBytes`, or end a refused one
  without a line: its metadata carries the configuration, `Retired`
  included, and from protocol 3 `RetiredKeys` (#648), which every Remove
  grows for good, and past about 8 100
  removals no snapshot was ever installed over TCP again (#634,
  `serveSnapshot`, `offerRefused`,
  `TestASnapshotOfferCarryingManyRetiredIDsIsInstalledOverTCP`). The memory
  double holds the same bound (`maxOffer`,
  `TestASnapshotOfferAboveTheFrameBoundIsRefusedAndLogged`).
- Report a leader known from heartbeats alone: a leader answered one of the
  node's reads within `ElectionTimeoutMax`, or the node leads (#541, #540,
  `probeLeader`). Keep a leader whose sync or apply has not moved for
  `ElectionTimeoutMax` (#554, `watchProgress`), or compact past a snapshot
  in flight (#550, `n.sending`).
- Let a learner raise the cluster-wide no-space alarm: its own cuts are held
  to the limit it announced, and once the state outgrew it its log reached
  its quota and the alarm refused every write of the cluster (#600,
  `guardSpace`, `TestALearnerTheStateOutgrewDoesNotRaiseTheClusterNoSpace`).
  Nor a node the configuration it holds does not name: a joiner offered no
  snapshot hears its leader and holds none, and its alarm refused every
  write of the cluster (#619,
  `TestAJoiningNodeOnAShortDiskDoesNotRaiseTheClusterNoSpace`).
- Write a caller's writer on the apply goroutine: an abandoned
  `SaveSnapshot` into a writer that stopped reading froze the node (#601,
  `copySaved`, `TestASaveSnapshotWriterThatStopsReadingDoesNotFreezeApply`).
- Hold a stream's pin past its peer's `pinBound` after its last byte, or
  once the log is tight: a receiver that never answers its verdict pinned
  the leader's compaction for good (#602, `pinAt`, `dropPin`,
  `TestAFollowerStuckInItsInstallDoesNotPinCompaction`,
  `TestTCPStreamWhoseReceiverNeverAnswersEndsWithItsContext`). Nor fix the
  bound for good: a receiver only slow to restore never caught up, and the
  bound doubles for a peer that still answered when its pin fell due (#610,
  `growPin`, `TestAFollowerSlowerToRestoreThanThePinBoundCatchesUp`).
- End a streamed snapshot's pin at a bound fixed from its stream's end: a
  follower that caught up by appends for longer than that, after a long
  transfer under a steady write rate, was compacted past and sent the
  newest snapshot cycle after cycle. The pin is renewed at its bound while
  its follower moved since and is no further behind than the stream's end
  left it (#771, `renewPin`,
  `TestAStreamedPinOutlastsItsBoundWhileItsFollowerCatchesUp`). Nor renew
  it for a follower that stopped or fell further behind: slower than the
  writes, it would hold the log growing until the log is tight
  (`TestARenewedStreamedPinEndsOnceItsFollowerNoLongerCatchesUp`). Their
  `valveRun` shuts the leader's frames to the follower once the stream's
  body is read (`holdTransport.drained`), before the follower commits its
  install and answers it: shut once `Stream` returned, the answer reached
  the leader first, which replicated through the open valve, and a
  follower caught up meanwhile ended its pin before the setup saw it
  (linux/386, "timed out waiting for the streamed snapshot's pin"; every
  run with 300 ms between the answer and `Stream`'s return).
- Shut a test's valve on the frames to a follower once its snapshot's
  stream ended: the follower answers the leader's next heartbeat as soon as
  its install took effect, before the transport's Stream returns, and raft
  rightly moves it out of the transfer and sends it appends (`ackMoved`).
  Shut from the stream's end, the valve let a frame through in about one
  run of three, and on a macOS guest whose stream returned late the
  follower caught up entirely before the stream's end left its pin, which
  `watchPins` dropped as caught up: the wait for the pin timed out. The
  valve shuts before the held stream is released, and `lateEnd` returns
  every stream late (#1459, `valveRun`,
  `TestAStreamedPinOutlastsItsBoundWhileItsFollowerCatchesUp`); the
  `drained` shut above stays, a second shut at the body's end that changes
  nothing once the valve is shut.
- Stream a snapshot to every peer in need at once, or as fast as the link
  allows: two learners joining together streamed two snapshots over the
  NIC and the TLS CPU of the data lane, one goroutine each, unbounded.
  `sendSnapshot` starts at most `MaxSnapshotStreams` (default 1); a peer
  beyond it waits in raft's snapshot state, holding no pin, and
  `serveWaiting` starts it, in `nextWaiter`'s order (below), when a stream
  ends (`streamWait`, cleared by `leadershipChanged`).
  Past `maxPacedStreams` (`ElectionTimeoutMax` over ten milliseconds, 200 at
  the default 2 s) `MaxSnapshotStreams` is refused by `refuseBounds` while the
  rate is set, `CONSENSUS_MISCONFIGURED` naming the bound: N streams on one
  pacer wait N slices between two reads, and past it `streamDue` cut
  healthy streams (#1485).
  `SnapshotStreamBytesPerSecond` paces every stream together with one token
  bucket on the node's clock (`pacer`, `node_pace.go`), never the wall
  clock: a read is cut to a tenth of the rate and paid after it, its
  `moved` mark renewed after the wait, so a paced stream never looks
  stalled to `streamDue`. `PeerHealthValue.SnapshotSent`/`SnapshotSize` say
  how far a stream is, `consensus_snapshot_stream_bytes_per_second` how fast
  each one went (#920, `TestTwoLearnersAreStreamedOneAfterTheOther`,
  `TestAPacedStreamEndsInItsSizeOverItsRate`,
  `TestThePacingWaitsOnTheInjectedClockOnly`). What a paced stream costs the
  data lane is `BENCH.md`'s `TCP/<device>/paced+stream` rows and the A/B
  lane's `cstream` (#1365): measure it against a cluster that keeps no state
  in its heap, or it measures that heap's collections instead.
- Say when a snapshot stream is too slow to end before the writes lift its
  pin (#1486, O4 of #920's safety review). A stream lasts `EncodedSize`
  over its rate R; when the writes bring the log to the tight band first
  (`logTight`, from `tightFrom` bytes), the pin stops holding, compaction
  passes the snapshot, and the follower needs another: #550's loop, which
  pacing makes reachable by configuration. `watchRateShort`
  (`node_rateshort.go`), on the loop's tick from `watchPins`, measures R as
  the stream's `progress` and the write rate as the log's `logBytes` over
  one sliding window of `rateWindowTimeouts` (4) maximum election timeouts,
  `rateSamples` (8) samples at most. Each `rateWindow` sums the growth from
  one sample to the next and leaves the falls out: read as the difference
  of its newest and oldest samples, a compaction during the stream read as
  a window without writes, and the flag fell for a window, then rose and was
  counted and logged again, once per compaction (D1 of #1486's review). A
  stream's window starts at its first sample past 0: its first read for a
  new stream, the accept for a resumed one, which stores the offset at
  once. A window spanning the offer's wait read a fraction of R and raised
  the flag for a stream fast enough. A lifted pin's fill is 0 (`pinFill`):
  it holds nothing, the loss is certain, and the flag stays up to the
  stream's end. Read from the rates, every cut compacting at once then,
  cuts about one a sample apart read no writes, and the flag fell and rose,
  counted again, at each change of their cadence (D1' of the review). A
  stream that waits for a slot (`MaxSnapshotStreams`) is never judged
  while it waits, though the log fills: there is no R without bytes. The samples are stamped with the wall clock's Unix
  nanoseconds, as a pin's `moved` and `since`: a clock stepped back
  freezes a window, one stepped forward dilutes it, for one window. It raises `PeerSnapshotRateShort` once
  (`EncodedSize` less the bytes sent) over R exceeds (`tightFrom` less the
  log's bytes) over the write rate, adds one to
  `consensus_snapshot_rate_short_total` by peer and logs the peer, both
  times and R at Warn; it lowers the flag once the transfer would end
  within `rateShortClear` (three quarters) of the fill, or when the stream
  ends. A stream that did not move over the window is left to `streamDue`.
  It changes nothing: the pin, the compaction and the pacing are as before.
  What an operator does with it: raise `SnapshotStreamBytesPerSecond`
  until the transfer fits (R at least `EncodedSize` over the fill time the
  line gives, with the other streams' share of the pacer), raise
  `MaxLogBytes` so the band is further away, or lower the write load while
  the follower installs. Left alone, the follower installs snapshot after
  snapshot and never catches up while the writes last. The signal is
  sufficient for #550's loop, not necessary: it counts the transfer alone,
  and the receiver's Restore and its catch-up by appends follow it, while a
  log turning tight then lifts the pin as well (`pinAt`). A stream that ends
  just within the fill raises nothing and may still loop: leave a margin
  for the install and the catch-up. `PeerSnapshotRateShort` takes the last
  of `PeerFlags`' eight bits: the next fact of a peer widens the type to a
  `uint16`, a change of the public API that v0 admits (ADR 0040)
  (`TestAStreamTooSlowForTheLogBudgetIsFlaggedCountedAndLogged`,
  `TestOnlyTheStreamTooSlowIsFlagged`,
  `TestTightFromIsWhereTheLogTurnsTight`).
- Serve the snapshot streams' queue first asked first served, voters and
  learners alike: under the default `MaxSnapshotStreams` of 1, a voter back
  after a compaction waited behind a replacement learner's 50 GiB at
  8 MiB/s, about 1 h 47, and the cluster ran without redundancy meanwhile
  (O1 of #920's safety review). The owner decided on 2026-11-15 that the
  voters are served first, without preempting a stream in flight (#1483).
  When a slot frees, `nextWaiter` serves the first voter waiting before any
  learner, and the first learner when no voter waits; among voters, and
  among learners, the first to ask goes first. A stream in flight is never
  cut for a voter: the queue is only served once a stream ends, so a voter
  that asks while a learner's stream is in flight still waits for its end:
  until it ends, its size over the rate when paced, plus at most `pinBound`
  while its receiver installs. The peers one Ready names go through the
  queue too (`streamSnapshots`), so a voter it names after a learner goes
  first. No learner
  starves: each learner counts the voters chosen that passed it
  (`queuedStream.passed`, the voters chosen that asked after it), and
  once the first learner was passed as many times as the configuration has
  voters besides the leader, it goes before the next voter — enough for a
  cluster that lost every other voter at once to get each back first, and
  a voter that keeps coming back passes it no more. A waiter's role is
  read from raft when the slot frees, never when it asked (`waiterRoles`,
  raft's `PeerStats`): a learner promoted while it waits is served as a
  voter, a voter removed — no longer in raft's snapshot state — is dropped
  (`TestAVoterIsStreamedBeforeALearnerThatAskedFirst`,
  `TestAFreedSlotServesTheFirstVoterBeforeAnEarlierLearner`,
  `TestALearnerIsPassedAtMostAsManyTimesAsThereAreOtherVoters`,
  `TestAWaitersRoleIsReadWhenTheSlotFrees`,
  `TestAReadysVoterIsStreamedBeforeItsLearner`,
  `TestAWaiterRemovedBeforeTheSlotFreesIsDropped`). Known limits: the bound
  ignores the quorum, so a learner passed `limit` times goes before a voter
  the commit needs (O2); a learner promoted while it waits can be served
  after a later learner when a voter is removed in the same window,
  unreachable under the defaults (O3); `passed` counts the voters chosen,
  not the streams started (O4).
- Accept an offer of the snapshot this node is restoring: it was streamed
  again and committed over the file the restore reads (#610,
  `answerRestoring`, `TestAnOfferOfTheSnapshotBeingRestoredIsRefused`).
- Publish an install's applied position before its snapshot is recorded as
  the node's newest: only the install's `retain` recorded it, after raft
  moved, and a node caught up past its log still reported the newest
  snapshot it held before to `Promote`, `watchUnfed` and Health, which
  `TestALearnerWhoseLimitIsRaisedIsFedInstalledAndPromoted` read under a
  sharded run (#1502). `restoreFrom` records it before `applied` moves
  (`TestAnInstallRecordsItsNewestSnapshotBeforeItsAppliedPosition`). When
  the appends carried `applied` past the snapshot between `stillFresh` and
  the restore's turn (`durIdx >= m.Position.Index`), `restoreFrom` restores
  nothing and records no newest snapshot size; it only raises
  `snapState.last` to the snapshot's index: the appends published `applied`, not the install,
  and the install's `retain` records the newest snapshot after (#1554).
- Publish an install's applied position before raft holds its
  configuration: `restoreFrom` moves `applied` on the applier and
  `installed` moves raft one exec later, so a turn between the two
  published `Status().Applied` past a removal the snapshot covers with the
  `Membership()` from before it (#1584). An install's restore item carries
  `hold`: the applier records the published position before `applied`
  moves (`pubHolds`, `pubHold`), `publish` reports it while a hold is left,
  and `installed` lets it go in the exec that calls `InstallSnapshot`,
  before that turn publishes (after it, when the loop ended first); a
  failed restore lets it go on the applier. A start restores with no hold:
  `newRaft` builds raft on the snapshot before its first publish.
  `WaitApplied` and `Barrier` read `applied`, never the published value, and
  are not delayed (`TestAnInstallPublishesItsAppliedPositionWithItsConfiguration`,
  `TestAStartOnASnapshotPublishesItsAppliedPositionWithItsConfiguration`,
  `TestARefusedRestoreDoesNotHoldThePublishedAppliedPosition`). Until then
  `TestANodeThatInstallsASnapshotRefusesItsRetiredKeys`, which waits for
  `Applied` and then reads `Membership()`, failed about once in 3,000 runs
  under `GOMAXPROCS=1`, when the scheduler ran that turn.
- Fail a restore on its read handle's Close alone: the snapshot was read in
  full and verified, so the Close says nothing of the state restored, and
  the pin goes either way. Returned, it made the install remove the copy
  and leave raft where it was while the machine, `applied` and the newest
  snapshot size stood at it (#1554). `restoreFrom` warns
  `consensus: snapshot handle close failed`, as `sendSnapshot` does, and
  the install carries on to `installed`
  (`TestARestoreWhoseHandleFailsToCloseStillInstalls`).
- Hand the machine a restore's second read checked per chunk only: a `.snap`
  cut from outside on a chunk boundary after `verifySnapshot` ended cleanly,
  the machine was restored from that prefix and `applied` moved to the
  snapshot's index (#1562). `restoreFrom` reads it through `snapshotReader`
  (SNAPSHOT_CORRUPT instead of `io.EOF` when the sizes or the SHA-256 differ
  from the metadata) and reads the rest to the end after a `Restore` that
  stopped short, before `applied` moves
  (`TestARestoreWhoseSecondReadIsCutIsRefused`). The SHA-256 costs nothing
  more: the chunk reader already hashed the second read, about 190 ms per
  256 MiB, and the comparison is lost in the noise (311 ms against 316 ms
  for 256 MiB of random data, 1.56 s against 1.54 s for text). A machine
  that consumed the cut stream before it failed holds what it read: as for
  any failed `Restore`, the node stops STATE_MACHINE_FAILED (see the next
  bullet but one).
- Refuse, and keep running, a restore whose `Restore` returned nil before
  its end was refused: the machine accepted the stream and may hold the
  snapshot's state N while `applied` stays at A. A machine that stops at the
  end of its value, as a `json.Decoder` leaving the final newline unread,
  then had the entries (A, match] handed after the restore applied over N
  a second time, and a durable one recorded a position below N with that
  state. Without the digest it just refused, the engine cannot tell a whole
  state from a prefix, so `restoreFrom` stops the node STATE_MACHINE_FAILED
  on the apply goroutine, before it takes another item; `restoreFailed`
  keeps the copy, and `restoreLatest` fails the start instead of falling
  back to an older snapshot, which a durable machine already past it would
  skip while keeping the state it accepted. On a file log the stop writes
  `STOP-STATE_MACHINE_FAILED`, and every later start is refused
  STOP_MARKER_PRESENT until an operator clears it. The stop itself is held by
  `TestARestoreWhoseSecondReadIsCutIsRefused` (its skim and framed cases), on
  a memory log, which writes no marker; the marker's write for
  STATE_MACHINE_FAILED and the refusal of the next start are held by
  `TestDataDirLockAndStopMarkers`, on a file log, apart from the install.
  Before an operator clears that marker, a `DurableStateMachine` must be
  verified or rebuilt: the next start trusts its `AppliedPosition`, and the
  machine accepted a state the engine never vouched for. The cause is not
  kept as a code: an EIO met by the `io.Copy` that follows a nil `Restore`
  becomes STATE_MACHINE_FAILED, STORAGE_FAILED survives only in the
  stop's `cause` text, and the marker is permanent, not limited to the
  start in progress.
- Keep running, or fall back at a start, after a `Restore` that returned an
  error: the engine cannot tell a machine that read aside and kept its state
  from one that decoded part of the stream into its live state, so it
  assumes the second. The entries (A, match] handed after the restore item
  were applied over that prefix, a state no correct node holds, a durable
  machine recorded their positions with it, which a restart resumed after,
  and a start's fallback to an older snapshot or a replay from index 1
  applied the log over it (#1582). `restoreRefused` stops the node on the
  apply goroutine, before the restore is answered (`restoreItem`'s
  `r.done`): `applyItems` reads `stopped` before every item, so none taken
  after the restore runs, no `Barrier` or `WaitApplied` is released, and
  `restoreFailed` (`install.go`), which stopped the node from the install
  goroutine once answered, finds it stopped and keeps the copy.
  VERSION_UNSUPPORTED stops on its own code with its marker (D18); a
  `DurableStateMachine`'s refusal stops STATE_MACHINE_FAILED through
  `n.stop`, with its marker, the prefix may be on its disk; a volatile
  machine's through `n.stopUnmarked`, with none: its state goes with the
  process, a supervisor starts it again on a new machine, which restores
  the kept copy, and a refusal that repeats then fails that start. At a
  start, a refusal fails the start STATE_MACHINE_FAILED for any machine,
  with no fallback (`refusesStart`); a snapshot the engine refuses before
  `Restore`, on its metadata or checksums, touched no machine and still
  falls back. No snapshot is offered again to the stopped node. The owner
  chose the stop (#1582): holding apply until a later `Restore` succeeded
  relied on that offer, which a new leader whose log covers the node's
  tail never makes, and putting raft back into NoTable at run time would
  accept offers below what the node applied
  (`TestARefusedRestoreStopsTheNodeBeforeAnyApply`,
  `TestAVolatileRestoreRefusedAtStartRefusesTheStart`,
  `TestADurableRestoreRefusedAtStartStopsTheNode`). A machine is written so
  that a failed `Restore` loses nothing: it decodes the stream into a new
  state of its own — a map, a temporary file or table — and swaps it in, a
  pointer under its lock or a rename, only once the whole stream decoded and
  `r` reached `io.EOF`; on any error it drops the new state and returns,
  the old one untouched. The tests' `kv` and `machine/`'s `KV` read aside.
  `machine/`'s `SQL` restores in one transaction and so loses nothing
  either; it says so as an `AtomicRestorer` (#1607), the sibling whose
  failed `Restore` left the state, its position included, as it was.
  `restoresAtomically` (`snapshot.go`) is the engine's one test of it:
  `restoreRefused` returns such a refusal as is, as every refusal was
  before #1582 — the install is refused, `restoreItem` lets its hold go,
  `restoreFailed` removes the copy (or keeps it on a node with no
  table; a removal that fails STORAGE_FAILED stops the node, marked, D4),
  raft stays where it was, and the
  entries handed after the restore continue the state the machine holds;
  a later offer, or a leader's appends, catch the node up. At a start,
  `refusesStart` lets it fall back, though `SQL`'s error carries
  STATE_MACHINE_FAILED. VERSION_UNSUPPORTED and a nil `Restore` whose end
  is refused still stop it, and so does a durable one whose
  `AppliedPosition` moved across the refusal or failed (`keptPosition`):
  `SQL` names no position after a COMMIT whose outcome it could not read
  back on the primary under the position row's lock (`restoreOutcome`,
  `readBack`; an acknowledgement lost after the server
  committed had it refuse with the old position over the snapshot's
  state). A machine that declares the sibling and breaks its contract
  otherwise diverges unseen: the engine has nothing more to check it with
  (`TestAnAtomicRestorerRefusedAtAnInstallKeepsRunning`,
  `TestAnAtomicRestorerRefusedAtStartFallsBack`, `machine/`'s
  `TestAnSQLFollowerWhoseInstallLoadFailsKeepsRunning`).
  For a machine that does not declare it, the only way out of such a stop
  or start refusal is a restart of the process, on a new machine: the machine whose `Restore` was refused is
  never handed to another node, since a start that then falls back — the
  copy rotted between its two reads, no older snapshot, a log from index
  1 — replays the log over the prefix it holds. Each attempt reads the
  snapshot twice (the check, then `Restore`), and a refusal that is
  deterministic fails every start: the supervisor restarts one node at a
  time, waiting for it to be ready before the next, and gives up past a
  bound (`lifecycle.Supervisor`'s `GiveUpAfter`, systemd's
  `StartLimitBurst`); otherwise it loops. An install's refusal stops at
  most f nodes at once, those outside the commit quorum that need an
  install, but it eats the margin until they rejoin.
- Feed the log to a learner whose announced limit the newest snapshot is
  over: it compacts nothing and its log filled its disk (#613,
  `watchUnfed`, `TestALearnerTheStateOutgrewIsNotFedTheLogPastItsQuota`).
- Leave a member's recorded `MaxSnapshotBytes` as its JOIN wrote it: a
  voter raised and restarted, #512's remedy, was held to the old one by
  every cut of every node, nothing was compacted and NO_SPACE refused every
  write (#677). `watchSnapshotLimit` (`node_snaplimit.go`) proposes, at each
  tick, the node's own limit in a `ChangeSnapshotLimit` when its record
  holds another above 0, off the loop, one at a time, one second after a
  refusal doubling to a minute — a leader of an earlier release refuses the
  kind (`TestARaisedSnapshotLimitReachesTheMembership`,
  `TestALearnerWhoseLimitIsRaisedIsFedInstalledAndPromoted`,
  `TestAnOlderLeaderRefusesTheLimitAndANewerOneRecordsIt`). Nor replace a
  recorded 0, which announces no limit (#591's trap), nor propose a lowering
  below the newest snapshot, the store's newest included, which a start
  under that limit may not have restored: it is said once and the record
  kept, or every cut would freeze
  (`TestALowLimitIsNeverOfferedMoreAndItsLoweringBelowTheStateIsNotProposed`).
  Only the member states its limit: raft refuses any other origin
  (`TestASnapshotLimitChangeFromAnotherNodeIsRefused`). A test's joiner
  that announces a limit runs with it, or it states its own once admitted
  (`joinWithLimit`).
- Cut again at an index whose snapshot is published: the commit renamed
  over a file a copy may hold open, which Windows refuses (#611,
  `publishedAt`, `TestASecondSaveOfAnIdleNodeDoesNotRecommitThePublishedSnapshot`).
- Read, rename or remove a file of the snapshot directory outside the
  store's lock: a listing, an `Open`, a publication's renames and a removal
  each hold `fileSnapshots.mu` over the files they touch, and a handle
  closes its file before its pin drops. Windows refuses a rename over, or a
  removal of, a file another handle holds open, and fails the open of one
  being renamed over or removed: the loop's listing beside a cut's
  publication or retention's removal stopped the node `STORAGE_FAILED`
  (#768, `rename`, `listed`,
  `TestAListingNeverMeetsAPublicationOrARemovalOfTheSameStore`). Nor sync
  under that lock: the loop lists through it (`writeMeta`, `Remove`,
  `sweepSpools`).
- Let `SaveSnapshot`'s copy write to `w` once the caller left (#612,
  `ctxReader`, `TestSaveSnapshotStopsWritingOnceTheCallerLeft`).
- Remove an answering member that may be the last voter a silent voter
  knows: that voter comes back hearing no one and the cluster loses its vote
  for good (#603, `strands`, `TestAStaleVoterIsNotLeftWithNoKnownPeer`,
  `TestARemovalThatMayStrandAStaleVoterIsRefused`). Never widen admission
  for it: a key is admitted only on a member's word or a configuration.
  Nor refuse the removal of a learner that never voted: it vouches for no
  one (#614, `neverVoter`,
  `TestAnAnsweringLearnerIsRemovedWhileAVoterIsAlreadyStranded`).
- Move an answering member that may be the last voter a stale voter
  knows, or count a voter that stays as its voucher at an address the
  stale voter does not know: it sends its PreVote to the address its own
  configuration names, and a voter down while the leader was admitted, C
  removed and then B moved came back hearing no one, refused by the
  leader's key, until one more failure left no leader (#761, `vouched`,
  `moveStrands`, `TestTheLastMemberAStaleVoterKnowsMovesOnlyOnceItIsBack`,
  `TestTheMoveOfTheLastMemberAStaleVoterReachesIsRefused`). The leader's
  own move is not judged: it dials every voter that lists it.
- Judge a voter that no longer answers on the configuration the leader
  last heard it at: it may come back over a truncated log, and #758's
  offline refusal reads only that log, which holds no change committed
  while it was down; B removed then, V came back silent over {A, B, V} for
  good (#763, `reachedBy`, `TestARemovalWhileAHeardVoterIsDownWaitsForIt`,
  `TestARemovalIsJudgedOnAVotersConfigurationOnlyWhileItAnswers`). At
  best: a voter that failed less than a vote window before the change, or
  before the change reached it, is still judged as heard; its truncation
  then reads the change from a live member (`liveRefusal`).
- Count the leader as a stale voter's voucher when that voter knows it as
  a learner only: a voter sends its PreVote to the voters of its
  configuration alone, and once the leadership moved to a member it did
  not know, nobody answered it with the record (#765, `vouched`,
  `TestTheLeaderAStaleVoterKnowsAsALearnerDoesNotVouchForIt`,
  `TestVouchedNeedsAStayingVoterOrTheLeader`).
- Count as a stale voter's voucher a member under another key than the
  non-zero one that voter pins for it, the leader included: a member whose
  pin `DenyPin` withdrew stays at its address, but every member refuses it
  once the change commits (#551), and C's removal admitted on B's count
  left A, down, coming back hearing no one (#773, `vouched`,
  `TestTheLastVoucherBesideADeniedPinIsRemovedOnlyOnceTheStaleVoterIsBack`,
  `TestARemovalCountsNoMemberWhosePinWasDeniedAsAVoucher`).
- Refuse a `DenyPin` for what it leaves a stopped voter with, or let it
  pass unsaid: fencing a key never waits for a voter that is down (the
  owner's option (c)), and `Remove(C)` then `DenyPin(B)` left A, down, with
  no voucher while the status, the audit line and every later refusal
  said nothing (#773). `Raft.Isolated` names every voter the guard finds
  stranded, and the withdrawn pin that leaves it so, by the guard's own
  `reachedBy` (`reach`, never a second judgement): the health's
  `PeerStranded` and `PeerPinDenied`, the `isolated` attribute of the
  audit line of a removal, a move or a `DenyPin` (`isolates`), and the
  `why` and `isolated` fields of a refusal the guard decides
  (`GuardRefusal`, `guardFields`)
  (`TestADenyPinThatLeavesAStoppedVoterNoVoucherIsSaidEverywhere`,
  `TestAStoppedVoterADenyPinLeftWithNoVoucherIsNamedWithItsCause`). A
  change forwarded from a follower is refused with the code alone: the
  answer frame carries nothing more, and the leader's health names only a
  voter stranded already, never one the refused change alone would strand.
  A test asks such a change of a leader that has just taken over only once
  that leader heard, in its term, the voters the change counts
  (`waitHeard`): `activeMajority` counts no voter not heard yet, and on
  NetBSD D judged the `DenyPin` of B before E or F first answered it in
  its term and refused it MEMBERSHIP_INVALID, A down and B cut leaving D,
  E and F the only majority it could count (#1374).
- Ask a test's promotion of whichever node leads once the learner applied
  a write. `promote` admits a learner its leader heard in its own term
  within the maximum election timeout, its durable progress within
  `PromoteLag` of the commit and at its admission; a learner's applying a
  write says none of that to a leader that took over since. An election
  under load moved the leadership in the stale voter's setup, and the new
  leader, D not heard yet at match 0, refused MEMBERSHIP_INVALID, rightly
  (#722); asked at once after a transfer it refuses 10 times of 10,
  MEMBERSHIP_INVALID or MEMBERSHIP_CHANGE_PENDING (#1392). The setup waits
  until the leader it asks heard D in its term, lately, at its commit, and
  asks again of the leader then after either refusal (`promoteWhenHeard`,
  `TestAPromotionAskedOfANewLeaderWaitsUntilItHeardTheLearner`).
- Send a test's membership change, a JOIN included, to the leader
  `tcpLeader` returns: it returns a node the moment it reports itself
  leader, and raft admits a change only once the term's no-op committed
  (`checkMembership`). On NetBSD a JOIN reached that leader first and was
  refused MEMBERSHIP_CHANGE_PENDING, rightly: the refusal proposes nothing
  and is TEMPFAIL, a refusal its caller sends again. `tcpSettledLeader`
  returns the leader once it committed an entry of its own term (#1458,
  `TestATCPJoinSentToTheSettledLeaderIsAdmitted`, the no-ops held;
  `TestATCPJoinerFollowsTheLeaderANotLeaderRefusalNames`).
- Lift a test's cut from the test's goroutine and want a lost read's
  resend answered. `sweepReads` resends a follower's read once, a maximum
  election timeout after it was sent, and answers LEADERSHIP_UNCONFIRMED
  at two: no read waits for an election, and a read lost twice is refused.
  A lift that came a maximum election timeout late lost the resend too
  (held 250 ms, the test failed 5 runs of 5). The cut is lifted on the
  follower's loop while the read is not resent yet, and an attempt that
  came too late is held to the refusal (the test's `lostOnce`, #1381).
- Drop #603's two bets on the leader, or let them pass unsaid: the leader
  counted at any address, and over a compacted log a voter listed after
  it taken to know it as a voter. Strict rules refuse D20's last move and
  every change while a base voter is down; the owner kept both (option
  (b)), and a voter reached only on one is named instead, since a
  hand-over to a member it does not know leaves it hearing no one (#765).
  `IsolationLeaderMoved` and `IsolationLeaderUnconfirmed` (the guard's
  `reach` with one bet left out), the health's `PeerLeaderMoved` and
  `PeerLeaderUnconfirmed`, the `isolated` attribute of the audit line of
  the leader's own move, a removal, a move or a transfer, and
  `warnHandOver` for a hand-over with no entry (`handOff`, `handOver`,
  `preferLeader`)
  (`TestALeaderThatMovedItselfIsSaidToBeAStoppedVotersLastVoucher`,
  `TestACompactedLogsBetOnAStoppedVoterIsSaid`).
- Cancel a snapshot stream because the log is tight: its pin's hold on
  compaction is lifted, for good, and the stream goes on; only a stream
  that is due is cancelled (`streamDue`). Cancelled with it, no stream
  outlived the band's first tick (#622, `releasePin`,
  `TestAStreamSurvivesATightLogOverTCP`,
  `TestTheVerdictBoundStillEndsAStreamOnATightLog`). Nor start the band
  before half way to the no-space alarm: within twice `LogReserveBytes` of
  `MaxLogBytes` alone, it covered the whole of a quota of at most twice the
  reserve, which the configuration accepts, and no pin ever held (#622,
  `logTight`, `TestAPinHoldsCompactionUnderAQuotaOfTwoReservesOrLess`).
- Bound a stream from its last byte only: a stream whose offer was never
  answered, the receiver's loop standing still in its judgment, and one to
  a peer removed meanwhile held the leader's compaction for as long as it
  led. A stream is due once it has not moved — offer, accept, a read of the
  snapshot — for its peer's `pinBound`, and once its peer left (#623,
  `streamDue`, `TestAnOfferNeverAcceptedDoesNotPinCompaction`,
  `TestRemovingAPeerCancelsItsSnapshotStream`); `Stream` reads the accept
  under `JoinTimeout` (`TestTCPStreamWhoseOfferIsNeverAnsweredEndsAtItsBound`).
  Nor let an offer wait in `Create` for the `Commit` of the same id: the
  loop stood still behind the spool's fsync. The install counts as
  restoring from before its freshness check, and the offer is refused
  `OVERLOADED` (#623, `markRestoring`,
  `TestAnOfferOfTheSnapshotBeingCommittedIsRefused`,
  `TestAReofferDuringTheCommitIsRefusedWithoutHoldingTheLoop`,
  `TestAReofferToAFollowerStuckInItsCommitDoesNotPinCompaction`).
- Position an offer's spool on the event loop: the store's `Create` sweeps,
  opens and, for a resume, reads the spool back whole, and a cold 1 GiB one
  held the loop past the sender's `JoinTimeout` (D5b), the judgment was cut,
  and every later offer read the spool back again. The loop screens and
  reserves (`judgeOffer`, `reservePosition`: one positioning at a time,
  `OVERLOADED` meanwhile), `positionOffer` positions off it, and a spool
  released with nothing written resumes from the offset kept in memory
  (#643, `fileSnapshots.resume`,
  `TestAResumeWhoseJudgmentOutlastsTheAcceptBoundCompletes`,
  `TestTheLoopRunsWhileAnOfferIsPositioned`). Nor accept a resume past the
  snapshot's encoded size: the sender refuses to open there, and every
  later offer resumed at the same offset (#643, `openSpool`,
  `TestAResumeIsNeverAcceptedPastTheSnapshotsEnd`).
- Judge whether a bench's writes on disk still run under the leader they
  are bound to by its published role and term alone: a leader whose
  fdatasync stalls hands its leadership over (#554), and from the moment
  the hand-off starts raft refuses every proposal `NOT_LEADER` while
  `Status` still says leader at the same term. The bench failed instead of
  skipping, main red on Windows (#762). `leadershipMoved` also reads the
  transfer in flight on the loop and takes `NOT_LEADER` for a change
  (`silenceUnderItsLeaderOnDisk`,
  `TestTheEndOfASilenceIsDurableOnlyAfterTheEntriesThatEndIt`,
  `TestTheSilenceBenchSkipsOnAHandOffInFlight`).
- Encode an append's entries once per follower, or mutate the body a
  `BatchSender` was handed: the leader builds one append per follower over
  the same slice of its log, and each was encoded and copied whole on the
  loop, up to `MaxBatchBytes` a follower a turn (#912). `sendShared`
  (`node_sendshared.go`) encodes a slice once per Ready (`appendBodies`,
  known by its first element's address and length), the Ready's headers in
  one buffer, each peer's part capped, and hands the same body to every
  peer; the TCP transport queues it as an `outFrame`, head then body,
  never written to (`TestAReadyEncodesTheEntriesOfItsAppendsOnceForEveryFollower`,
  `TestALeaderTurnEncodesItsEntriesOnceWhateverItsFollowers`, two
  allocations a turn of 64 entries with two followers as with four). Nor
  give `MemoryTransport` the sibling: the suites' doubles embed it and
  filter or delay through `Send`, which a promoted `SendShared` would
  bypass; a transport without it is sent `AppendMessage`'s frames as before
  (`TestATransportWithoutTheSiblingIsSentWholeFrames`).
- Read raft's `Status` on the loop where no membership is read, publish a
  configuration that did not change, build the published status on the
  heap before comparing it, or grow a frame without entries from nil: the
  leader's loop paid them at every turn (#912). `Status` clones both
  memberships at each call, and the loop called it two to four times a
  turn — `handleProposals`, `leadershipChanged`, `publish`, `checkTurn`
  and the tick's reads — for a role, a term, a leader or a timing; the
  clones were over a third of `MEM/propose`'s allocations (ADR 0152,
  amendment of 2026-11-12) and half of the bench cluster's bytes. The loop
  reads raft's `Summary`, `Status` without `Conf` and `Committed`, wherever
  it reads no membership (the compiler holds it: a `SummaryValue` has
  none); `publishConf` asks `SameConf` whether the configuration in force
  is the one published, and clones it, through `Status`, only once it
  changed; `publish` compares the status on the stack and moves only a
  changed one to the heap; and `entrylessFrame` encodes a heartbeat, an
  acknowledgement or a vote in one buffer of `wire.MessageHeaderLen`, the
  same bytes. Only reads of raft, on the loop: nothing it decides, persists
  or sends changes (`TestSummaryIsStatusWithoutItsMemberships`,
  `TestSameConfIsTheComparisonWithStatusConf`,
  `TestSameConfSeesAMembershipEntryAppended`, raft's
  `TestPerfAllocsSummary` and `TestPerfAllocsSameConf` at 0,
  `TestATurnThatChangesNothingPublishesWithoutAllocating`,
  `TestAFrameWithoutEntriesIsEncodedInOneAllocation`; `BENCH.md`'s `TURN`
  rows).
- Promise more of a `Barrier`'s refusal than "may be NOT_LEADER, nothing
  read, safe to retry": the cases are the code's and move with it. Today a
  queued read is handled at the loop's next turn (`ops_wait.go:32`,
  `node.go:1412-1418`); it is then handled by the node's state: a leader
  serves it itself, a follower forwards it to the leader it knows, and a
  node that knows none refuses NOT_LEADER (`raft/leader.go:1741-1756`); once registered, a leader change before
  the confirmation refuses it (`node.go:1938-1941`, `node.go:2022-2025`);
  once confirmed it waits for the application, which a leader change no
  longer refuses (`apply.go:475-497`).
- Hand the loop a `Barrier` through `exec`, or handle the Ready per read:
  each closure ran in its own turn and flushed its read alone, so N
  concurrent reads cost N heartbeat broadcasts (#1108). `Barrier` queues
  on `readq`; `onReads` registers every read queued, asks raft for each,
  then handles the Ready once, and `flushReads` opens one round after the
  whole batch is registered, so no read rides an older round. A read
  queued after the loop's last turn is answered by `failAllOnStop` or by
  `awaitRead`'s wait on `loopDone`. `consensus_read_rounds_total`
  (`Raft.ReadRounds`) counts the rounds
  (`TestBarriersQueuedInOneTurnShareOneRound`,
  `TestLeasedBarriersOpenNoRound`,
  `TestABarrierQueuedAfterTheLoopEndedIsAnswered`). Their manual cluster's
  `elect` asks its read only once every follower holds the leader's commit:
  a follower that has not heard it answers a heartbeat with generation 0,
  which sizes no lease (#698), and a round it confirmed, the read's or one
  still in flight, left the lease test's leader with a lease of 0 on the
  stopped clock (#1390, one run in 12 under `-race` and `GOMAXPROCS=1`;
  the raft side is `extendLease`'s same-instant round).
- Read the wall clock in the transport for an age, a backoff or an expiry:
  a link's age against `MaxConnectionAge`, the redial backoff, the peer
  certificate's end and the accept backoff ran on `time.Now`, so no test
  could age a link or end a backoff but by sleeping (#948).
  `TransportConfig.Clock` (nil is `clock.System`) reads them all; the only
  wall-clock readings left are the deadlines the kernel arms, written
  `conn.SetDeadline(time.Now().Add(d))` with `d` what the injected clock
  left (`serveMember`'s read deadline). `TestTransportNeverWaitsOnTheWallClock`
  holds the production `tcp*.go` to it over the AST, the BUILD shipping them
  as data (`TestALinkPastMaxConnectionAgeIsRetiredOnTheClock`,
  `TestARedialBacksOffOnTheClock`, on a `ManualClock`).
- Wake the callers of `waitApplied` with a `sync.Cond`, or keep the
  results of a forward in a map: `applied1` broadcast to every parked
  `Barrier` and `WaitApplied` caller, each re-checking its index under `am`
  and parking again, R callers times E entries, and each call launched a
  helper goroutine to turn `done` into a broadcast; with a forward
  outstanding every entry wrote a map, appended to an order slice and,
  past 4 096, deleted and resliced (#1109). A parked caller is a one-slot
  channel in `appliedQ`, a min-heap by index (`kernel/collections/heap`'s
  `IndexedHeap`) that `releaseApplied` pops only up to the applied index,
  O(1) when none is due; `waitApplied` selects on it, `done` and
  `loopDone`, and one that gives up removes its handle. The results are a
  ring of `resultRing` slots, `index % 4096`, each carrying its index,
  allocated at the first forward (`keptResult`). `BENCH.md` records
  applied1 at 0 allocs/op
  (`TestWaitAppliedReleasesNoCallerBeforeItsIndex`,
  `TestWaitAppliedLaunchesNoGoroutine`,
  `TestTheResultRingAnswersOnlyItsOwnIndex`,
  `TestApplied1KeepsAResultWithoutAllocating`).
- Pack commands into one entry inside the engine: a product of many tiny
  commands packs them with `multi/`'s `Packer` and `Machine`, on top of
  `Replicated`, and the log, wire and apply code stay as they are (#926,
  `multi/CLAUDE.md`, `multi/BENCH.md`).
- A snapshot stream cancelled on `MemoryTransport` ends as cancelled, as a
  closed TCP connection does: a read of the body that fails under a
  cancelled context returns the context's error, never the receiver's
  `SNAPSHOT_CORRUPT`, so the sender does not read its sound snapshot back
  nor log that a peer found it corrupt; a body that ends short with nothing
  cancelled stays `SNAPSHOT_CORRUPT` (#1484,
  `TestACancelledSnapshotStreamIsNotACorruptVerdict`).
