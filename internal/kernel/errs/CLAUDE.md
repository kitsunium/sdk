<!-- updated: 2026-09-28T19:19:15Z -->
# internal/kernel/errs/

## Purpose

SDK-wide typed-error meta-infrastructure. Every error returned from SDK code is a `*errs.Error` carrying a dotted-quad `Code`, a stable `Reason`, a wire-safe `Public` message, a log-only `Private` message, optional structured `Fields`, and an intrinsic wrap trail. Consumers reach it through `pkg/v1/errs`, which re-exports the introspection surface and a construction half that never panics (`New`, over `NewRuntime`, and `Wrap`); inside the SDK, emitter packages call `Define` / `Wrap`. Code range `0.0.0.*` is reserved for documentary meta-codes (`0.0.0.1`..`0.0.0.6`, never instantiated as `*Error` sentinels).

## Surface

```go
// Sentinel-style constructor (panics at init on invalid args).
func Define(code Code, reason, public, private string, opts ...DefineOption) *Error
func NewError(code Code, reason, public, private string, opts ...DefineOption) *Error // alias of Define, for tooling
func Static(code Code, reason, public, private string, http, exit int) *Error // Define's sibling (ADR 0176): constants only, no validation, linker-initialised

// Runtime constructor: never panics — invalid args return a 0.0.0.1-4 validation *Error.
func NewRuntime(code Code, reason, public, private string, fields ...FieldValue) *Error

// Per-error overrides.
func WithHTTPStatus(status int) DefineOption // default 500
func WithExitCode(code int)     DefineOption // default 70 (EX_SOFTWARE)

// Attach a cause. Origin wins when cause is already *Error.
// ExitCode (optional, default 70) sets the wrapping Error's exit status on the
// stdlib-cause path — the origin-wins path inherits the cause Error's instead.
type WrapParams struct{ Code Code; Reason, Public, Private string; ExitCode int }
func Wrap(cause error, params WrapParams, fields ...FieldValue) *Error

// Closed scalar union for structured metadata.
type FieldValue struct{ /* ... */ }             // read back with Key() / StringValue()
func String(key, val string) FieldValue
func Int(key string, val int) FieldValue
func Int64(key string, val int64) FieldValue
func Bool(key string, val bool) FieldValue
func Float(key string, val float64) FieldValue
func NewFieldValue(key, val string) FieldValue // same as String

// Canonical "M.L.P.S" text → Code; any other shape is a 0.0.0.5 *Error.
func ParseCode(s string) (Code, error)

// Shared traversal for the public fixed accessors. Keep the concrete result internal.
func Origin(err error) *Error

// Sentinel matching.
func HasCode(err error, c Code) bool                  // walks Unwrap() error AND Unwrap() []error
func HasReason(err error, reason string) bool
func NewPrefixMatcher(prefix, mask Code) *PrefixMatcher // CIDR-style; pass to errors.Is

// The audit's package marker — there is no runtime registry.
func RegistryMarker() string
```

Getters on `*Error`: `Code() / Reason() / Public() / Private() / Fields() / Trail() / TrailTruncated() / HTTPStatus() / ExitCode() / Error() / GoString() / Unwrap() / Source()`, and `Params()` — the sentinel restated as the `WrapParams` a wrap of a foreign cause takes (its code, reason, public and private messages, exit status; no HTTP override), which the L6 vendor adapters wrap a vendor's error with instead of copying the fields by hand. The Layer/Major/Package/Serial octets are reached via `e.Code().Layer()` etc. — composable on the typed `Code`.

Package-level Of-accessors walk the Unwrap chain: `CodeOf / ReasonOf / PublicOf / PrivateOf / FieldsOf / HTTPStatusOf / ExitCodeOf / TrailOf`. All return the typed `Code` / `string` / etc. — no int variants. `CodeOf`, `ReasonOf`, `PublicOf` and `PrivateOf` return `(value, ok)`, ok false when the chain holds no `*Error`; an `*Error` always carries a non-empty reason, public and private text, so for those three ok is false exactly when the string is empty.

## Conventions

- **Dotted-quad `Code` (uint32, MM.LL.PP.SS).** ADR 0005. Const-expressible via hex literals (`0x01_03_02_05`); `Pack(major, layer, pkg, serial)` is runtime-only. Masks: `MaskByMajor /8`, `MaskByLayer /16`, `MaskByPackage /24`, `MaskExact /32`.
- **`Define` validation rules** (`validate.go`):
  - `code != 0` and `uint32(code) <= 0x7FFFFFFF` (int32 round-trip safety)
  - `code.Layer() != 0` unless code is one of the six meta-codes (`metaCodeAllowed` whitelist)
  - `reason` matches `^[A-Z][A-Z0-9_]*$`
  - `public` non-empty, ≤120 runes, no `\n` or `\r`
  - `private` non-empty
  - Violations panic at init with `"[<meta-code> <REASON>] <detail>"` — operators grep for the meta-code.
- **Origin-wins on `Wrap`.** When `Wrap` receives an `*errs.Error` cause (directly OR behind a stdlib wrapper, via `errors.AsType[*Error]`), the result inherits Code/Reason/Public/Private/HTTPStatus/ExitCode from the cause; only `Fields` accumulate and `params.Code` is appended to the trail. To relabel, define a fresh sentinel.
- **Runtime `Wrap` policy.** Bad `WrapParams` at runtime does NOT panic — Wrap returns `*Error{CodeInvalidWrapParams}` preserving the cause (ADR 0005 v5 HIGH fix).
- **Trail cap 16, origin-preserving truncation.** `appendTrail` keeps `[origin] + last (cap-2) entries + newest`; `trailTruncated` is monotonic. A `next == 0` is silently dropped (poison-pill defence).
- **`Error()` format (ADR 0005).** `"[<origin>[ <- <wrap1>[ <- <wrap2>...]][ (truncated)] <REASON>] <public>"`. Regex: `\[[\d.]+(?: <- [\d.]+)*(?: \(truncated\))? \w+\]`. NEVER contains Private or Fields — safe to bubble across any boundary.
- **A rendering allocates once: its result.** `Code.String`, `Code.Padded`, `(*Error).Error` and `PrefixMatcher.String`/`Error` write every code in place (`appendCode`, `appendPadded3`) into a stack buffer or a `strings.Builder` grown once, and copy it out a single time; `(*Error).renderedLen` sizes `Error()` exactly, trail and `(truncated)` marker included (`Test_renderedLenIsExact`, `Test_octetRenderingsAgree` sweeps every octet). A string concat of `Code.String()` results, or a `Grow` hint instead of the exact length, puts the extra allocations back — `BENCH.md` holds the numbers.
- **`Is` protocol three-way dispatch.** `*PrefixMatcher` → CIDR match over origin + trail. `*Error` with non-zero Code → semantic equality by (Code, Reason). Anything else → pointer equality.
- **AST audit (`registry_external_test.go`).** Enforces three invariants across `internal/` + `pkg/` + `third-party/` + `framework/` (ADR 0147) — over every package shipped in the `//:audit_sources` filegroup, which since ADR 0020 is the COMPLETE set of `errs.Define` emitters (ring + every logger middleware/sink were previously excluded — issue #35):
  1. Every `errs.Define` / `errs.Static` Public is a string literal (no `fmt.Sprintf`, no concat).
  2. Reason mirrors EITHER `screamingSnake(varName)` (bare style, `WriterNil` ↔ `"WRITER_NIL"`) OR `screamingSnake(CodeConst − "Code")` (namespaced style per ADR 0006, `CodeRingFull` ↔ `"RING_FULL"` while the short var `Full` would not). Either derivation passes — ADR 0020.
  3. No two `errs.Define` / `errs.Static` calls resolve to the same **numeric Code value**. Keyed on the resolved value, not the identifier name: two distinct identifiers folding to one dotted-quad (aliases, masked expressions) is exactly the collision the old name-keyed audit passed green (V1/V93/V100).
  Failure fails `bazel test //internal/kernel/errs:errs_test` (also run by `make test`). **Adding a new `errs.Define` or `errs.Static` emitter requires an `audit_srcs` filegroup in its `BUILD.bazel` AND an entry in `//:audit_sources`** — otherwise it ships unaudited under Bazel.
- **Range-ownership audit (`registry_ownership_external_test.go`, ADR 0035).** The audit above answers *is this code unique*; it structurally cannot see two packages sharing an `MM.LL.PP` with different `SS` bytes — no value ever collides, so range squatting passed green. Two further checks close that:
  1. `TestAuditPrefixExclusivity` — no range is declared by two packages.
  2. `TestAuditPrefixOwnership` — every declared range is present in `codeRangeOwners` and matches. Catches a package moving into a range that is reserved but unused, which exclusivity alone cannot see.

  Keyed on Code **constant declarations**, not `Define` call sites: `internal/core/data/codec` declares the whole `0.2.2.*` block and never calls `Define`, so a Define-keyed audit was blind to it. `codeRangeOwners` is **never derived from the constants it audits** — a table derived from `docs/error-codes.yaml` (itself generated from the constants) would record any squatter as the rightful owner and stay green. Since ADR 0164 kit writes it, into `gen_ranges_test.go` (in `errs_test`), from `design/sdk.yaml`'s `codes.ranges` — a block authored apart from the packages' `codes:`, which the constants are written from — so the audit still compares two independent inputs.

  Out of scope, deliberately: cross-package selector values are re-exports, not definitions; a `Code`-typed constant not named `Code*` is machinery, not an allocation (the CIDR masks `MaskByMajor` … `MaskExact`); an explicitly non-`Code`-typed constant is not a code whatever its name.

  Everything else is IN. A conversion (`CodeX = errs.Code(0x…)`) and an untyped alias of a constant are declarations exactly like the typed form — the collector used to skip any spec without a declared type, so a squat in the conversion spelling was invisible. An `iota` group is evaluated, continuation specs included, and only this package's own Layer-0 block is exempt — iota-numbered, Layer 0, in `internal/kernel/errs`, which `validateDefineArgs` reserves at runtime and `codeRangeOwners` deliberately does not list. And a spec named like a code (`Code` followed by an upper-case word — `Codec` is not one) that fits none of the above — an untyped literal, a variable with no value — is reported as unresolved and FAILS both audits: a spec skipped in silence is a squat nobody sees. `TestAuditPrefixCollectorFailsLoudOnAnUnclassifiableCodeSpec` pins the refusal and the names it must leave alone.

  **Adding a domain costs one entry in `design/sdk.yaml`'s `codes.ranges`, then `kit gen`, in the same commit as its codes.** Never renumber a published code to fit the table — correct the table. `TestAuditPrefixChecksDetectViolations` proves both checks fail on the violations they claim to catch.
- **`Static` (ADR 0176).** A sibling of `Define`, not a change of it (ADR 0039): constants only, the body is ONE composite literal — no validation, no panic, no variadic, no closure — so the call inlines and the sentinel is initialised by the linker (measured with Go 1.27.2: `can inline Static`, the variable in the data section, no `init` for its package, also under `-race`, `GOARCH=386` and `-N`). Anything added to its body (a statement, a `panic`) costs the inlining, so `kit check`'s inline rule would catch it. It does not validate: the design does (`kit gen`, ADR 0176 §3), and the registry audits (`isSentinelCtor`) and `check-audit-coverage.sh`, `check-core-symmetry.sh` and `tools/genindex` read `Static` as they read `Define`. It has six parameters, over KTN-FUNC-MAXPARAM's five, and that rule reads no `exclude_functions` (kodflow/ktn-linter#734). Grouping the statuses in a struct was measured and refused: the pointer is hoisted but the two fields are stored by a package `init`, so the sentinel is no longer fully static. Not re-exported by `pkg/v1/errs`, like `Define`. Since ADR 0176 PR 3 (kit rc.9, `codes.static` in `design/sdk.yaml`) every generated sentinel of the SDK — 683 in `gen_codes.go` files — is written with `Static` from the design's `exit:` and `http:` fields; `Define` stays for a sentinel whose design keeps `options:` (none today) and for code outside the design.
- **Meta-codes are documentary.** 0.0.0.1..6 (`CodeInvalidCode / Reason / Public / Private / CodeString / WrapParams`) appear in Define panic messages and in `newValidationError` outputs; they are NEVER returned to callers as sentinel `*Error` values.
- **A structural failure obeys rule 4 too (#469).** `newValidationError` takes a Public AND a Private: the Public is one of `validate.go`'s fixed literals (`publicReason`, `publicTooLong`, … — at most 120 runes, no newline, never the caller's argument), the Private carries the detail, the caller's reason quoted through `clipEcho` (64 runes, then `…`, cut on a rune boundary). `Define`'s init panic is `Error()` + `": "` + `Private()`, so the developer still reads the offending value; `Wrap`'s fallback copies the failure's Private into its own. `validate_rule4_external_test.go` pins every branch.

## How to declare a sentinel (emitter packages)

Since ADR 0160 §2 a service package's codes are declared in the core package at
its path — here the logger engine's, in `internal/core/observe/logger` — and the
service only returns them.

```go
// core/observe/logger/codes.go
const CodeWriterNil errs.Code = 0x00_03_01_01 // 0.3.1.1

// core/observe/logger/errors.go
var WriterNil = errs.Define(CodeWriterNil, "WRITER_NIL",
    "Log handler requires a non-nil writer",                       // public, literal, ≤120 runes
    "service/observe/logger.NewTextHandler called with nil io.Writer")     // private (log-only)
```

The variable name dictates the Reason — change one, change the other; the AST audit refuses divergence.

## Do NOT

- Use `fmt.Errorf` / `errors.New` in production code — every SDK error MUST route through `Define` or `Wrap`. `make guard` (sdkguard's SDK002, run by `make lint` and CI's lint gate) fails on either call anywhere under `internal/`, `pkg/`, `third-party/` and `framework/`, this package included: its bootstrap errors are `newValidationError` struct literals (`error.go`), so it needs no exemption and has none. The AST audits in this package do not check this rule.
- Put sensitive values in `Public`. That string lands on the wire.
- Pass a non-literal `public` to `Define` — the AST audit fails the build.
- Use `errors.Is(err, sentinel)` for code-only matching; use `errs.HasCode(err, code)` or a `NewPrefixMatcher` target for that. (`Is` does semantic match by (Code, Reason), which is fine — but the intent is clearer with `HasCode`.)
- Return a `*PrefixMatcher` from a function as `error`. It implements `error` only to satisfy `errors.Is`; escape would silently leak into error chains.

## Verification

```
bazel test --config=race //internal/kernel/errs:errs_test
# OR
cd internal/kernel && GOWORK=off go test -race -cover ./errs
# coverage target: 97.3%
```

Tests: `error_external_test.go` (Define/Wrap/getters/Error() invariants), `accessors_external_test.go` (every Of-accessor against sdk/stdlib/nil), `field_external_test.go` + `field_internal_test.go` (closed FieldValue union), `code_external_test.go` (dotted-quad packing + masks), `parse_external_test.go` (`ParseCode` string→Code), `parse_fuzz_external_test.go` (`FuzzParseCode`: a parsed string is the one canonical form of its Code, the `Padded()` form is refused, and `Pack` → `String` → `ParseCode` round-trips), `prefix_matcher_external_test.go` (CIDR matching over origin + trail), `trail_internal_test.go` (cap + truncation), `trailof_external_test.go` (`TrailOf`), `validate_internal_test.go` (every structural rule), `registry_external_test.go` (SDK-wide AST audit), `registry_ownership_external_test.go` (range-ownership audit, ADR 0035) against `gen_ranges_test.go` (`codeRangeOwners`, GENERATED by kit from `design/sdk.yaml`'s `codes.ranges` — ADR 0164). The `*_bench_test.go` files produce `BENCH.md`. `perf_fixtures_test.go` (race off) holds the fixtures of the design's budgets — `Pack`, the four `*Error` field reads and `HasCode` allocate nothing, and `Pack` and the field reads inline and leak nothing (ADR 0165) — which `gen_perf_test.go`, written by kit gen, counts; kit check measures the inline and escape halves itself.
