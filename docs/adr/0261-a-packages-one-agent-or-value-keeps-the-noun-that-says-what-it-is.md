# ADR 0261 — a package's one agent or value keeps the noun that says what it is

- **Status**: Accepted on 2026-12-18 — 3 assisted finding(s) of KTN-STRUCT-ROLE-STUTTER
- **Date**: 2026-12-18
- **Deciders**: SDK maintainers
- **Area**: security
- **Need**: decision
- **Related**: kitsunium/sdk#1680, kodflow/ktn-linter#1361

## Context

ktn-linter v1.54.0 reports 3 KTN-STRUCT-ROLE-STUTTER finding(s) on this tree as assisted: each rests on a heuristic, and only a verdict signed by a human and pinned to the declaration dismisses it. Each target was reviewed against the code; where a better form existed, the code was changed instead. These are the ones where the code stays.

## Decision

`session.SessionValue` follows the SDK's naming of value types with the Value suffix, and the bare `session.Value` would read as the data a session carries. `forward.Forwarder` and `redact.Redactor` are each the package's one agent, named for the package's action, as `log.Logger` and `regexp.Regexp` are.

- `internal/core/security/session/session_value.go` `type:SessionValue`: The bare form session.Value would read as 'the value a session holds', i.e. the caller's data the type carries in its Data map, not the session itself. The SDK names its immutable value types with the Value suffix (MessageValue, DeliveryValue, HTTP1RequestValue), so SessionValue is the session as a value; dropping the package name loses the noun that says what the value is.
- `internal/service/app/forward/forwarder.go` `type:Forwarder`: forward.Forwarder is the package's one agent, named for the action the package is named for, as log.Logger, regexp.Regexp and list.List are. A shorter name (forward.Queue, forward.Store) would describe its storage rather than its job, which is to forward batches.
- `internal/service/security/redact/redact.go` `type:Redactor`: redact.Redactor is the package's one agent, named for the package's action, as log.Logger and regexp.Regexp are. The other candidates (redact.Config is taken, redact.Plan names an internal cache entry) would name a part, not the thing callers build and keep.

The block below is what ktn-linter reads (`docs/adr`, its default verdict directory). Each entry is pinned to the declaration it judged: a change to that declaration brings its finding back. An entry dismisses nothing until `decided_by` and `decided_on` are filled in by the maintainer.

```yaml verdicts
verdicts:
  - rule: KTN-STRUCT-ROLE-STUTTER
    reason: heuristic
    path: internal/core/security/session/session_value.go
    decl: "type:SessionValue"
    occurrence: "type:SessionValue"
    pin: v1:df32ec4ffb47c7d1b3270b0a99276f76fe39c7fb0cc99770e24bd6a08c13e0a1
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-STRUCT-ROLE-STUTTER
    reason: heuristic
    path: internal/service/app/forward/forwarder.go
    decl: "type:Forwarder"
    occurrence: "type:Forwarder"
    pin: v1:70ee4c8c70d9026a68ad1202cffd00355234f4aae6119294d676abf4b2a3e62c
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
  - rule: KTN-STRUCT-ROLE-STUTTER
    reason: heuristic
    path: internal/service/security/redact/redact.go
    decl: "type:Redactor"
    occurrence: "type:Redactor"
    pin: v1:c006b05ddeacbfbba9958664ed645342cea2552cb7f3ef07e558c19bad893804
    reviewed_by: "ai:claude-opus-5-5"
    decided_by: "human:kodflow"
    decided_on: "2026-12-18"
```

## Consequences

Once signed, the 3 finding(s) leave ktn-linter's report. A later edit of one of these declarations changes its pin, and the finding returns for a new review.

## Breaking changes

None. No code changes with this record.

## Alternatives considered

The three types that stuttered without a reason were renamed in kitsunium/sdk#1680 (`ssh.Identity`, `encwrite.Writer`, `tee.Sink`). The shorter candidates here (`session.Value`, `forward.Queue`, `redact.Plan`) name something else.

## References

- kodflow/ktn-linter#1361 — the lint gate this record unblocks
