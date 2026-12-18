# ADR 0255 — a parameter keeps its concrete type where its identity or its cost is the contract

- **Status**: Accepted on 2026-12-18 — 6 assisted finding(s) of KTN-API-MINIF
- **Date**: 2026-12-18
- **Deciders**: SDK maintainers
- **Area**: net
- **Need**: decision
- **Related**: kitsunium/sdk#1680, kodflow/ktn-linter#1361

## Context

ktn-linter v1.54.0 reports 6 KTN-API-MINIF finding(s) on this tree as assisted: each rests on a heuristic, and only a verdict signed by a human and pinned to the declaration dismisses it. Each target was reviewed against the code; where a better form existed, the code was changed instead. These are the ones where the code stays.

## Decision

Each parameter below keeps its concrete type because the value's identity (the one shared atomic word, the one pooled buffer) or the cost the type avoids (a buffer's storage reused across exports) is what the function promises. An interface would admit a value that is not the shared one, or hide the reuse.

- `internal/service/net/loop/packet_uring_linux.go` `func:addMoved`: a is the shared moved-packets counter of the loop; the contract is that every ring adds to that very *atomic.Uint64 which Stats reads. An interface would admit a counter that is not the one Stats publishes and puts an indirect call on the packet path.
- `internal/service/net/loop/stats.go` `func:storeU`: storeU publishes into the loop's *atomic.Uint64 statistics; the identity of the shared word is what Stats reads. An interface would admit a counter Stats does not see.
- `internal/service/net/loop/stats.go` `func:storeI`: storeI publishes into the loop's *atomic.Int64 statistics; same argument: the shared word's identity is the contract.
- `internal/service/observe/internal/otlp/sender.go` `func:gzipInto`: gzipInto reuses the buffer's storage: it calls Reset, then writes, then the sender reads Bytes. That is the *bytes.Buffer's contract, not an io.Writer's; an interface narrow enough to hold Reset, Write and Bytes is the buffer's own method set under another name.
- `internal/service/observe/metrics/handler_prometheus.go` `func:(*prometheusHandler).recycle`: recycle puts the buffer back into a pool of *bytes.Buffer; Reset is called on the very object the pool will hand out again. An interface would let a value that is not a pool member be put back.
- `internal/service/proc/exec/seal_unix.go` `func:sealWith`: missing is a process-wide memo, read and written by every spawn: whether the kernel lacks the sealing call. Its identity (one *atomic.Bool for the process) is the contract; an interface over Load alone would hide that it is also stored.

The block below is what ktn-linter reads (`docs/adr`, its default verdict directory). Each entry is pinned to the declaration it judged: a change to that declaration brings its finding back. An entry dismisses nothing until `decided_by` and `decided_on` are filled in by the maintainer.

```yaml verdicts
verdicts:
  - rule: KTN-API-MINIF
    reason: heuristic
    path: internal/service/net/loop/packet_uring_linux.go
    decl: "func:addMoved"
    occurrence: "param:a"
    pin: v1:adad81abdb7cd48b076b73609a20532a2042764b6359eed8966de68dd6cfd83e
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-API-MINIF
    reason: heuristic
    path: internal/service/net/loop/stats.go
    decl: "func:storeU"
    occurrence: "param:a"
    pin: v1:3f0a07e3e083d07e62980cfe1b029d5fdd12046da36a36d196a901b35d2871b3
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-API-MINIF
    reason: heuristic
    path: internal/service/net/loop/stats.go
    decl: "func:storeI"
    occurrence: "param:a"
    pin: v1:c7eb31059d572d63c7864079b5b65a4770d2bc808c4b52eafea875ff9e36aec9
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-API-MINIF
    reason: heuristic
    path: internal/service/observe/internal/otlp/sender.go
    decl: "func:gzipInto"
    occurrence: "param:dst"
    pin: v1:c6fcbfed38e6a89506eef16b78c37f8a1bce165a4917dcd58789333897cca918
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-API-MINIF
    reason: heuristic
    path: internal/service/observe/metrics/handler_prometheus.go
    decl: "func:(*prometheusHandler).recycle"
    occurrence: "param:doc"
    pin: v1:9897b565aeea98aab995ac77f979c772480290b3efb0fbef0eea3d167547f867
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-API-MINIF
    reason: heuristic
    path: internal/service/proc/exec/seal_unix.go
    decl: "func:sealWith"
    occurrence: "param:missing"
    pin: v1:16372f9c397f7fe7fd4a86b8c263f5c23fb4da832fb3d4cbaababa83846091b2
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
```

## Consequences

Once signed, the 6 finding(s) leave ktn-linter's report. A later edit of one of these declarations changes its pin, and the finding returns for a new review.

## Breaking changes

None. No code changes with this record.

## Alternatives considered

Four findings of the same rule were fixed in code instead, because neither identity nor cost was the contract: `writeServices` became `servicesChart`, which returns its string; `encodeSliceInto` writes to an `io.Writer`; YAML's `appendHexDigits` and the double-quoted chain above it take and return a `[]byte`, as strconv's Append functions do; genindex's `symbol` takes the doc text it reads.

## References

- kodflow/ktn-linter#1361 — the lint gate this record unblocks
