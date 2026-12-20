<!-- updated: 2026-12-20T09:00:00Z -->
# pkg/v1/errs/

## Purpose

Public **introspection and construction** of SDK errors (ADRs 0019 and 0266). Consumers see `error` and use the accessors for identity, routing and diagnostics. Use `Define` for a provider sentinel, `New` for a fresh error and `Wrap` to preserve a cause.

## Module

`github.com/kitsunium/sdk/pkg/v1/errs` is a Go module of its own since ADR 0171,
whose `go.mod` is in this directory and holds every package beneath it: a
consumer requires it at its own version, and a fix here moves no other family.
It requires `internal` and the families its packages and tests import, as
`design/sdk.yaml`'s `modules:` declares.

## Contents

```
doc.go       — the package comment (both halves: introspection and construction);
               kit writes it from `design/kernel/errs.yaml` (ADR 0167)
gen_facade.go — aliases, constants, matchers and generated forwarding functions
accessors.go — ReasonOf, PublicOf, PrivateOf, HasAnyCode and HasAnyReason
construct.go — Define, New, Wrap and the FrameworkMajor, MinAppMajor and MaxMajor constants
accessors_external_test.go / construct_external_test.go — the facade suites
               (see Verification)
accessors_bench_test.go — the benchmarks BENCH.md's first table comes from
facade_bench_test.go — one call to each forwarded name: BENCH.md's
               variable-against-forwarder table
BENCH.md     — generated benchmark report
USES.md      — the interactive use-case tabs, hand-authored because HTML in a Go
               doc comment renders as literal text
```

`README.md` is the consumer-facing intro (construction, Public/Private split, HTTP status policy, code-space rules, semantics reminders) — written by `tools/genindex` from the committed `docs/api` (`make docs-readme`, ADR 0167).

## Conventions

- **Pure aliases.** `type Code = kerrs.Code` / `type Field = kerrs.FieldValue` / `type WrapParams = kerrs.WrapParams` — same Go type identity as the kernel value. Sharing a `Code` / `Field` between SDK and consumer code is free at runtime and at the type checker.
- **Fixed accessors.** `ReasonOf`, `PublicOf` and `PrivateOf` read the kernel's `Origin` directly. Keep each inline budget in `design/sdk.yaml` and the origin search in the kernel. A consumer must never be able to change another consumer's lookup by assigning to a package variable.
- **Construction.** The public `Define` validates a provider declaration at runtime and returns a typed error even on invalid input. Check its code before installing the provider. The kernel's panic-at-init constructor stays internal.
- **Code ownership.** The SDK owns majors 0 through 62. Framework owns 63. Independent providers and applications agree on unique codes in 64 through 127. Compare catalogs before integrating providers. There is no global registration.
- **Introspection walks the chain.** The `Of`-accessors all walk the `Unwrap() error` *and* `Unwrap() []error` chain and return the deepest `*errs.Error` value encountered. Origin wins on `Wrap` — the observed `Code` is the cause's, never the wrap site's.
- **No package code range.** `pkg/v1/errs` emits no errors of its own (no `codes.go`, no `errors.go`). It is a re-export layer; every code observable through it originated in some other package (origin wins on wrap — ADR 0005).
- **Single typed accessor per concept.** `CodeOf(err) (Code, bool)` returns the typed `Code`; the layer octet is composable via `code.Layer()`. There is no int-returning shim and no parallel `LayerOf` — the kernel exports exactly one accessor per field and `pkg/v1/errs` forwards it unchanged.
- **PrefixMatcher routes via `errors.Is`.** Use `NewPrefixMatcher(code, mask)` (combined with `MaskByMajor` / `MaskByLayer` / `MaskByPackage` / `MaskExact`) for CIDR-style code routing inside dashboards / middleware. Single-code matching uses `HasCode(err, c)` which is cheaper.
- **Fields are read through `FieldsOf` and the `Field` alias's own methods.** `FieldsOf(err)` forwards to the kernel accessor unchanged — every field on the chain, oldest cause first, newest wrapper last, a copy, `nil` without an SDK error — and a `Field` answers `Key()` and `StringValue()`. There is no map-shaped or by-key helper on purpose: a key can appear at several depths of one chain, and the caller is the one who knows which depth it wants.
- **A field value is a clause the emitter chose, never a secret it was given.** Names, positions, reasons: `mail.ParseURL` names the part of the URL that is wrong and never the URL; the secret domain names a secret, never its value. That is what makes `FieldsOf` safe to expose, and the accessor's doc says so. A `cause` field is the exception to "chosen" — a foreign error's text, as its library wrote it.
- **Defaults.** HTTP status 500 and exit code 70 apply when the status is zero. Public `Define` accepts an HTTP status and `WrapParams.ExitCode`. SDK sentinels use the design fields `http:` and `exit:` (ADR 0176).

## Do NOT

- **Expose `PrivateOf(err)` output in any user-facing channel.** HTTP responses, gRPC responses, error pages, user-facing logs — never. `Private` is diagnostic-only. Use `PublicOf` for wire-safe messages (literal, ≤120 runes per kernel contract).
- Construct an `*errs.Error` by struct literal or expose the concrete type — `New` / `Wrap` return `error`, and the struct stays unexported so it cannot be forged.
- Re-export a function through a variable. Use a generated forwarder or a designed function with an implementation.
- Expose the kernel constructor or the concrete error type in a public signature. Sentinels must have explicit type `error`.
- Allocate third-party codes below `MinAppMajor` or over `MaxMajor`.
- **Put `FieldsOf` output on the wire.** Safe to read is not safe to publish: fields are diagnostics like `Private` — authz attaches the subject, the action and the resource — and they go to logs and operator reports only.
- Parse `StringValue()` back into a type — it is a rendering for reading, and the kernel promises nothing more.
- Rely on specific default values beyond 500 / 70 — emitter packages may override per error, and a future ADR may broaden the defaults.

## Generated

`gen_facade.go` is kit's (ADR 0166): every alias, re-exported constant and variable, and forwarder of this package is declared in the `facade:` of `design/kernel/errs.yaml`, doc comments included, and kit writes it. Where this file names another file as holding one of them, read `gen_facade.go`: `doc.go` holds the package comment, which kit writes from the design (ADR 0167), and the hand-written files the declarations of their own. Change a re-export, or its doc comment, in the design and run `kit gen` (then `make api` and `make docs-readme`); `make api-check` fails on a `gen_facade.go` edited by hand.

The three string accessors are in the design's `functions:` section. Their signatures and comments are checked by kit. Their bodies are hand-written.

## Verification

```
bazel test --config=race //pkg/v1/errs:errs_test
# Fallback:
cd pkg/v1 && GOWORK=off go test -race ./errs/...
```

`go build -gcflags='github.com/kitsunium/sdk/.../errs=-m=2' ./pkg/v1/errs` from the workspace reports inline costs. Run the external consumer with `node docs/migration/errors/run.mjs --check` from the same directory.

`accessors_external_test.go` walks every accessor against a real failure path (`logger.NewText(Config{})` → `WriterRequired`) and against stdlib-only / nil cases, and reads `mail.ParseURL`'s `problem` clause through `FieldsOf` — in order under a consumer's own wrap, with the URL's password in no field and no rendering.
