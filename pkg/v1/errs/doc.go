// Package errs provides public constructors, accessors and matchers for
// SDK errors. Use [Define] for a provider sentinel, [New] to construct an
// error at runtime and [Wrap] to preserve a cause. Each constructor returns
// an [error] and reports invalid input as a typed validation error.
// Use [CodeOf], [ReasonOf], [HTTPStatusOf] and [ExitCodeOf] to route errors
// without depending on the concrete kernel type.
//
// # Goals
//
//   - Typed dotted-quad codes. Every SDK error carries a Code uint32
//     packed as MM.LL.PP.SS (Major / Layer / Package / Serial).
//     Composable octets — code.Layer(), code.Package() — let routers
//     branch without parsing.
//   - Public / Private split. PublicOf returns a wire-safe message
//     (≤120 runes, no newline). PrivateOf returns the diagnostic
//     envelope — never surface it to consumers.
//   - Validated construction + introspection. Consumers mint typed errors
//     through [New] / [Wrap] (runtime-validated, never panicking) and query
//     received errors through the Of-accessors; the concrete *errs.Error type
//     stays unexported, so it can be built and inspected but never forged.
//   - HTTP / exit-code mapping. Each error has an HTTPStatusOf
//     (default 500) and ExitCodeOf (default 70 / EX_SOFTWARE) so HTTP
//     handlers and CLI binaries can return an SDK error verbatim.
//   - CIDR-style matching. NewPrefixMatcher(code, mask) + errors.Is
//     route entire code-ranges (one package, one layer, one major)
//     with a single call.
//
// # What's shipped
//
// Seven accessors, four predicates, two code helpers, four mask presets, one
// matcher constructor, and the two methods that read a [Field]. Each function
// forwards to internal/kernel/errs or combines its accessors. ReasonOf,
// PublicOf and PrivateOf are fixed functions. Callers cannot replace the
// diagnostic policy of another application by assigning a package variable.
// Public sentinels have type error. Match with errors.Is and inspect with
// the accessors here. Do not send PrivateOf, FieldsOf or a cause over a public
// channel. A foreign wrapper may include its own sensitive text.
//
//	| Symbol                                | Kind       | Returns / role                                            |
//	|---------------------------------------|------------|------------------------------------------------------------|
//	| errs.CodeOf(err)                      | accessor   | (Code, bool) — typed dotted-quad, 0/false if none          |
//	| errs.ReasonOf(err)                    | accessor   | (string, bool) — SCREAMING_SNAKE reason                    |
//	| errs.PublicOf(err)                    | accessor   | (string, bool) — wire-safe message (≤120 runes)            |
//	| errs.PrivateOf(err)                   | accessor   | (string, bool) — DIAGNOSTIC ONLY, never surface            |
//	| errs.HTTPStatusOf(err)                | accessor   | int — HTTP status, default 500                             |
//	| errs.ExitCodeOf(err)                  | accessor   | int — POSIX exit code, default 70 (EX_SOFTWARE)            |
//	| errs.FieldsOf(err)                    | accessor   | []Field — the chain's fields, oldest first; nil if none    |
//	| field.Key()                           | field read | string — the key the emitter chose, such as "problem"      |
//	| field.StringValue()                   | field read | string — the value as text; "" for the zero Field          |
//	| errs.HasCode(err, c)                  | predicate  | bool — true if c appears in the Unwrap chain               |
//	| errs.HasAnyCode(err, c1, c2, …)       | predicate  | bool — variadic OR over multiple codes (routing on a set)  |
//	| errs.HasReason(err, r)                | predicate  | bool — same with the reason string                         |
//	| errs.HasAnyReason(err, r1, r2, …)     | predicate  | bool — variadic OR over multiple reasons                   |
//	| errs.NewPrefixMatcher(code, mask)     | matcher    | PrefixMatcher — use with errors.Is for range routing       |
//	| errs.Pack(major, layer, pkg, serial)  | code ctor  | Code from four octets                                       |
//	| errs.ParseCode(s)                     | code ctor  | Code from "M.L.P.S" string                                 |
//	| errs.MaskByMajor / Layer / Package    | mask const | feed NewPrefixMatcher for the relevant subnet              |
//	| errs.MaskExact                        | mask const | exact-code match (equivalent to HasCode)                   |
//
// Type aliases: errs.Code (a uint32), errs.Major / Layer / PkgCode /
// Serial (octet types), errs.PrefixMatcher.
//
// # Surface
//
// Accessors walk the Unwrap chain (both `Unwrap() error` and
// `Unwrap() []error`) and return the deepest *errs.Error value
// encountered. Defaults document the behaviour when no SDK error is
// present:
//
//	func CodeOf(err error)       (Code, bool)    // 0 / false if none — typed dotted-quad
//	func ReasonOf(err error)     (string, bool)  // "" / false if none
//	func PublicOf(err error)     (string, bool)  // "" / false if none
//	func PrivateOf(err error)    (string, bool)  // "" / false if none — DIAGNOSTIC ONLY
//	func HTTPStatusOf(err error) int             // 500 default
//	func ExitCodeOf(err error)   int             // 70 (EX_SOFTWARE) default
//	func FieldsOf(err error)     []Field         // nil if none — oldest cause first
//	func HasCode(err error, code Code) bool
//	func HasReason(err error, reason string) bool
//
// Octets are reached on the typed [Code] itself: code.Major(),
// code.Layer(), code.Package(), code.Serial(). No separate LayerOf
// accessor exists — the kernel exports exactly one accessor per field
// and this package forwards it unchanged.
//
// # Quick start
//
//	import (
//	    "github.com/kitsunium/sdk/pkg/v1/errs"
//	    "github.com/kitsunium/sdk/pkg/v1/observe/logger"
//	)
//
//	_, err := logger.NewText(logger.Config{})  // nil Writer → fails
//	// 0x01_01_00_01 = 1.1.0.1 (pkg/v1/observe/logger WriterRequired under ADR 0005).
//	if errs.HasCode(err, 0x01_01_00_01) {
//	    // configuration problem on our side
//	}
//	if public, ok := errs.PublicOf(err); ok {
//	    fmt.Println("wire-safe message:", public)
//	}
//	if code, ok := errs.CodeOf(err); ok {
//	    fmt.Println("layer:", code.Layer())
//	}
//	fmt.Println("HTTP status:", errs.HTTPStatusOf(err))
//
// # The Public/Private split
//
// [PublicOf] returns the wire-safe message (≤120 runes, literal, no
// interpolation). Send it in HTTP/gRPC responses, error pages, and
// user-facing surfaces.
//
// [PrivateOf] returns the detailed log-only message. DIAGNOSTIC ONLY.
// Never put it in a response, an error page, or anything the end user
// can see. It exists so observability tooling can correlate a request
// ID with a detailed server-side explanation in the log backend
// without re-logging the entire chain.
//
// Both return the text and whether an SDK error was found, as [ReasonOf]
// does: ("", false) when the chain holds no SDK error. An SDK error always
// carries both texts — construction refuses an empty one — so ok is false
// exactly when the text is empty. Import only pkg/v1/errs to read either.
//
// # Reading the fields an error carries
//
// [FieldsOf] returns the structured clauses the emitters along the chain
// attached, oldest cause first and newest wrapper last, as a copy the caller
// owns. Each is read with Key and StringValue — the value as text: a string
// verbatim, a number in decimal, a bool as true or false. A key may appear at
// more than one depth of a chain, which is why no map-shaped accessor exists:
// the caller decides which depth it wants.
//
//	_, err := mail.ParseURL(raw)
//	for _, field := range errs.FieldsOf(err) {
//	    if field.Key() == "problem" {
//	        fmt.Println("SMTP URL", field.StringValue()) // "has a port that is not a number from 1 to 65535"
//	    }
//	}
//
// A field value is a clause an emitter CHOSE to attach — a name, a position, a
// reason — and no SDK emitter attaches a value it was given to protect:
// mail.ParseURL says which part of a URL is wrong and never quotes the URL,
// whose userinfo is the password; the secret domain names a secret and never
// its value. That rule is what makes the fields safe to read, and a consumer
// minting its own errors with [New] and [Wrap] owes its readers the same. The
// one field whose text the SDK does not write is "cause", which carries a
// foreign error's message as its library wrote it.
//
// Safe to read is not safe to publish: fields are diagnostics, like
// [PrivateOf] — authz attaches the subject, the action and the resource — so
// they belong in a log line or an operator's report, never in an HTTP response
// or an error page.
//
// # HTTP status policy
//
// [HTTPStatusOf] defaults to 500 when the error does not carry an
// explicit override. That default is deliberate for internal failures
// but it is a leak-by-default anti-pattern for domain errors that are
// really 4xx (validation, not-found, conflict, authorisation). Such
// errors should pass the appropriate status to [Define]. The status
// travels with the origin through subsequent wraps.
//
// # Semantics reminders
//
//   - Origin wins on wrap. An error born in service/observe/logger (code 31xx) and
//     observed through pkg/v1/observe/logger keeps its 31xx code — the Code
//     describes the origin, never the observation surface.
//   - errors.Is keeps stdlib semantics. For code / reason matching use
//     the explicit [HasCode] / [HasReason] helpers; errors.Is(err,
//     context.Canceled) still walks the chain through errs.Wrap.
//   - Default HTTP / exit codes are global (500 / 70). Per-error
//     overrides come from the HTTP status and WrapParams.ExitCode supplied
//     to [Define].
//
// # PrefixMatcher routing
//
// [NewPrefixMatcher] returns a sentinel that classifies any wrapped
// error by Code prefix when used through errors.Is. Combine with
// [MaskByMajor] / [MaskByLayer] / [MaskByPackage] / [MaskExact] for
// CIDR-style code routing in dashboards / middleware. Single-code
// matching uses [HasCode] which is cheaper.
//
// Package errs — construction half of the public error API.
//
// gen_facade.go re-exports the read-only introspection surface; construct.go
// and the Field helpers re-exported beside it are the *construction*
// surface, so that an external consumer (any module adopting this SDK, with
// no internal/ access) can mint typed SDK errors rather than only
// inspecting SDK-origin ones. Together they let a downstream
// codebase migrate off fmt.Errorf / errors.New onto the SDK error model
// wholesale — every error carrying a dotted-quad Code, a wire-safe Public
// message, and a log-only Private envelope.
//
// # Construction vs. Define
//
// The SDK validates generated sentinels against the design before shipping.
// External providers use [Define] for a sentinel, [New] for a new error
// and [Wrap] to preserve a cause. All three validate their inputs at runtime.
// A structural failure (bad code, non-SCREAMING_SNAKE reason,
// empty/over-long/multiline public, empty private) returns a typed validation
// error (CodeInvalidCode / Reason / Public / Private) — the result is always a
// usable, introspectable SDK error, never nil and never a panic.
//
// # Code space for third-party modules
//
// The dotted-quad MM.LL.PP.SS taxonomy (ADR 0005) assumes a coordinated Major
// (MM) octet. Reserve 0 through 62 for SDK declarations, including historical
// allocations retained during migration. Major 63 belongs to new Framework
// declarations. Owners must allocate distinct codes in their manifests.
// There is no process-global registration. [Define] uses the Framework or
// application range and accepts HTTP and exit overrides. [New] and [Wrap]
// also reconstruct existing identities. A provider assigns its own codes in
// [MinAppMajor, MaxMajor] (0x40–0x7F). Declare them as hex literals exactly as
// the SDK does internally:
//
//	// myapp/errcodes.go — Major 0x40 is application-owned, never SDK-issued.
//	const (
//	    CodeUserNotFound errs.Code = 0x40_01_01_01 // 64.1.1.1
//	    CodeOrderExpired errs.Code = 0x40_01_02_01 // 64.1.2.1
//	)
//
//	var ErrUserNotFound = errs.New(CodeUserNotFound, "USER_NOT_FOUND",
//	    "user not found", "lookup miss in users table")
//
// The Major ceiling is 0x7F because every Code must round-trip through a
// positive int32 (the kernel keeps the top uint32 bit clear); 64 application
// majors is far more than the SDK's semver line will ever consume.
package errs
