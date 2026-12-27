<!-- updated: 2026-10-05T00:00:00Z -->
# framework/internal/core/entitlement/

## Purpose

The contract for deciding whether this machine is entitled to run this build
(ADR 0079): the one port the decision needs from its environment, the values a
vendor-signed roster carries, and the sixteen sentinels a refusal can name.
Interfaces and immutable values only.

Code range `0.2.35.*` (`0x00_02_23_*`), owned solely by this package. It is a
layer-2 value although the package is the framework's: it moved here from the
SDK library's `internal/core/entitlement` with ADR 0158, and a code keeps its
value when it moves (ADR 0160) — `codeRangeOwners` points the range at this
directory. Imports: the standard library and `internal/kernel/errs`, nothing
else (framework/CLAUDE.md rule 1).

## Contents

| File | Role |
|---|---|
| `doc.go` | the package comment — kit writes it from the design (ADR 0167) |
| `entitlement_interface.go` | the `Identity` port and its siblings: `BoundProver` (ADR 0092), `PreviousOfferer`, which offers the key a machine is replacing (ADR 0272), `MessageSigner`, which signs for an access point (ADR 0276) |
| `roster.go` | `RosterValue` (+ its lookups `SubjectFor` / `CIEntitlementFor`), `SubjectValue`, `CIEntitlementValue`, `RosterLifetime` |
| `ciaccount.go` | `CIAccountValue` and its roster `Key` (`github:<id>`, `gitlab:<host>:<id>`), `GitLabHost` — which issuers name an instance (ADR 0264) |
| `grant.go` | `GrantValue` (+ `Deadline` / `Expired` / `HasRight`) — what a successful verification hands back — and `GrantDeadline` |
| `status.go` | `StatusValue` — what a cached roster says, never a grant (ADR 0273) |
| `term.go` | `TermValue`, read by `TermOf` from the two signed dates — the end of a term and of its grace — and `TermState`, where it stands at an instant (ADR 0280); the only place the two dates are combined |
| `rights.go` | `RightsValue`, built by `NewRightsValue`: the rights signed, or that no list was (ADR 0281) |
| `origin.go` | `OriginValue` — one place a roster is published |
| `gen_codes.go` | the range (seventeen codes) and its sixteen sentinels — written by kit gen from `design/framework/entitlement.yaml` (ADR 0164) |
| `grant_internal_test.go` | the three dates a grant is bounded by |
| `term_internal_test.go` | what a grace adds, the notice, and a CI seat in its grace |
| `rights_internal_test.go` | what a list grants, and that no list is not an empty one |
| `roster_internal_test.go` | the public/private split of both roster lookups |
| `port_internal_test.go` | the freeze, guarded by a compile rather than by a comment |

## Why-this-shape

- **`Identity` is three methods, and none of them says "ssh".** `Discover`,
  `Fingerprint`, `ProvePossession`. The verification engine needs to know which
  subject this machine claims to be, what fingerprint the roster should hold for
  it, and that the claim can be proven — nothing about how the material is
  stored. The ssh implementation is the connector module
  `framework/connectors/ssh`, because `golang.org/x/crypto/ssh` reaches
  `golang.org/x/sys`, which the SDK and its framework ban (ADR 0034, ADR 0158).
  A consumer with its own key custody implements the three methods and inherits
  none of that graph.
- **`ProvePossession` returns only an error.** A nil error IS the proof.
  Anything else returned here would be a second thing the caller had to verify,
  and the first thing an attacker would try to forge.

- **The port is FROZEN at three methods, and `BoundProver` is how it grew
  anyway.** `matchSubject` asked `Fingerprint` what the machine presents,
  compared the answer ITSELF, then asked for a proof — so the AUTHORISED
  fingerprint never crossed the port and no implementation could bind to it.
  Material replaced between the two calls is signed for. The fix is ADR 0039's
  sibling and not a fourth parameter: `Identity` is reachable through
  `framework/entitlement.Identity`, so the freeze binds, and ADR 0040 §4 states the
  version does not matter for an interface. Past the ADRs, widening would not
  even buy the binding — an implementation can accept the parameter and ignore
  it — while guaranteeing that every implementer stops compiling.
  `TestAThreeMethodDoubleStillSatisfiesIdentity` fails to COMPILE if the method
  is folded in; its twin asserts the sibling is a separate contract, so the
  fallback path stays reachable. ADR 0092.

- **The sibling's ABSENCE is documented, not papered over.** An `Identity` that
  does not implement `BoundProver` keeps the window between the two calls open,
  and nothing here can close it for an implementation that has not offered to
  have it closed. Said in the port's doc comment, in `provePossession`'s, and in
  ADR 0092 — never guaranteed in one place and caveated in another.
- **`ErrRosterUnreachable` is not a refusal.** It says "cannot decide", and a
  caller that treats it as "decided no" turns a network outage into a
  revocation. It is the single most important distinction in the range, which
  is why it has its own code rather than sharing one with `ErrRevoked`.
- **`SubjectFor` reports absence as revocation.** A subject that was never
  approved and one that was removed are indistinguishable from a roster, and the
  safe reading of both is the same. Its doc comment says so where a caller reads
  it, rather than leaving the merge implicit. A roster that LISTS a subject with
  an empty fingerprint joins them under the same sentinel and is separated only
  by the `condition` field: it is a broken publisher, not a withdrawal.
- **Both roster lookups are total on a nil receiver.** `Roster` is aliased into
  `framework/entitlement`, so a consumer can hold a nil one; `CIEntitlementFor` has
  refused it since it was written and `SubjectFor` used to dereference it. Both
  now refuse, fail-closed, with `condition=no roster to check against`. Not
  `ErrRosterUnreachable`, which means "cannot decide, retry" — retrying a nil
  pointer never terminates.
- **`Deadline()` exists because the FIELD cannot answer the question a
  scheduler asks.** `NotAfter`'s zero value means "not recorded" — the shape a
  grant seeded from a bare timestamp carries — and the fallback to
  `VerifiedAt+RosterLifetime` lived inside `Expired` and nowhere else. So a
  consumer reading the field to schedule its next check read the zero instant and
  could not derive the deadline the SDK would actually apply; polling was its only
  option, which is how a grant expiring a second after a check keeps authorising
  until the next tick. `Expired` is now DEFINED in terms of `Deadline`, because
  two copies of one rule is how a field and a method come to disagree about when
  a grant died, and `TestGrantValueExpiredAndDeadlineCannotDisagree` probes one
  nanosecond either side rather than an hour. Honouring the deadline is the
  CONSUMER's job and nothing here enforces it — no goroutine, no timer, no
  callback — which is said in `Expired`'s own comment, on the field, and in the
  facade, rather than guaranteed in one place and caveated in another.

- **`GrantValue` carries the deadline, not just the instant.** A daemon aging
  against `VerifiedAt` alone kept serving past the roster window that authorised
  it. The deadline is the tightest bound in play, so the grant cannot outlive its
  evidence.

- **`GrantDeadline`'s bounds are VARIADIC because the rule is about documents,
  not about two of them.** It took the roster's window and the subject's term —
  exactly the two a DEVICE grant rests on — and a CI seat rests on a third, the
  Actions token that proved the run is real. So `ciseat.go` bounded a seat by the
  roster and lived for up to a day on a thirty-minute proof, contradicting the
  invariant `NotAfter`'s own comment states one file away. Variadic rather than a
  fourth parameter so the device call sites read unchanged; a caller with nothing
  extra to name passes nothing extra. Zero still means "not recorded" and is
  skipped, never minimised over, or every grant would be born dead.

- **`ErrRosterStale` covers two conditions, and the second is not a new
  situation.** A window that has CLOSED is the absolute bound. A roster
  SUPERSEDED by a newer signed decision the client already accepted is the
  relative one — its own window may be wide open and it is still the replay of a
  statement the vendor has replaced, which is the other half of the replay bound
  this sentinel has always advertised. Only the `condition` field separates them,
  because the resolving action does not differ: publish, or fetch, a current
  roster. A sixteenth code was considered and refused: a caller mapping sentinels
  to exit codes and advice lives downstream of this module, and a new one falls
  through to its default — the defect `authenticateRoster`'s unsentinelled decode
  failure already paid for once.
- **A refusal names no account, no uuid and no deadline.** `CIEntitlementFor`'s
  four refusals render one byte-identical sentence, and `SubjectFor`'s renders
  another; which account, which uuid, which term closed and when travel as
  `errs` FIELDS. A refusal that quotes the identifier back confirms it to
  whoever presented it, and a roster can be read one probe at a time that way.
  The `condition` field is what keeps the four tellable apart for the operator
  who is entitled to the difference — losing the particular and leaking it are
  both defects, and `TestNoParticularReachesThePublicSentence` asserts both
  directions.

- **A CI account is keyed by its forge** (ADR 0264). `ciEntry` reads a bare key
  as GitHub's and never as GitLab's; with both spellings present the earliest
  recorded term wins, and revoking by removal means removing both. `CIAccountValue.Key` returns "" for an account with no
  unambiguous key, which `CIEntitlementFor` refuses.
- **`RosterValue` only gains fields.** `Test_RosterValue_isReadByTheDecoderOfV06215`
  holds a frozen copy of the shape installed binaries decode with.

- **A grace is a second date, and `TermOf` alone reads it** (ADR 0280). One that is not
  after the term, or that has no term to follow, is dropped there, so no caller can end a
  licence earlier or give an end to one without a term. The state is computed from the
  dates and feeds no decision.

- **No list of rights and an empty one are two values** (ADR 0281). The zero
  `RightsValue` grants everything; `NewRightsValue()` grants nothing. It holds a text, not a
  slice, so that `GrantValue` stays comparable.

## Do NOT

- Return the zero `RightsValue` for a list that could not be read: that grants everything.

- Compare a subject's or a seat's `ExpiresAt` to a clock outside `TermValue`: the grace would be
  forgotten on that path, and a machine would be served by one source and refused by
  another.

- Loosen `GitLabHost` to accept a path, or a GitLab id that is not a decimal
  number: either lets two accounts share one key.

- Add a key format, a file path, a URL scheme or an environment-variable name
  here. Those belong to one product's distribution and live in the service's
  `ProductValue`.
- Fold `BoundProver`'s method into `Identity`, or add any other method to it.
  The port is published through a `framework/entitlement` alias and Go satisfies interfaces
  structurally, so it breaks every downstream implementation at compile time with
  no deprecation window (ADR 0039, ADR 0040 §4). Extend by a sibling; two named
  tests fail the build if this is tried.
- Add a "verification disabled" value however it is spelled. The zero
  `RosterValue` entitles nobody, which is ADR 0031's requirement for this
  domain.
- Call `fmt.Errorf` here, or interpolate a particular into a public sentence.
  Refusals are `errs.Wrap(Sentinel, errs.WrapParams{}, errs.String(…))` — the
  shape every other `internal/core/*` package uses — so origin-wins keeps the
  sentinel's Code, Reason, Public, Private and exit status and the call site
  adds only fields.
- Import anything under `internal/` but `internal/kernel/errs`. This is the
  framework's code now, and ADR 0147 §2 holds it to `pkg/v1/*`, the standard
  library and that one package.

## Verification

```sh
bazel test --config=race //framework/internal/core/entitlement:entitlement_test
bazel test --config=race //framework/internal/service/entitlement:entitlement_test
```
