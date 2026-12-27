package entitlement

import (
	"time"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
	svcent "github.com/kitsunium/sdk/framework/internal/service/entitlement"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

// RosterLifetime is how long a signed roster stays usable. It bounds how long a
// revoked subject keeps working offline, and how long a captured roster can be
// replayed — the same bound, read from either side.
const RosterLifetime time.Duration = coreent.RosterLifetime

// CIProviderGitHub is the CIAccount provider of a GitHub Actions run.
const CIProviderGitHub string = coreent.CIProviderGitHub

// CIProviderGitLab is the CIAccount provider of a GitLab job.
const CIProviderGitLab string = coreent.CIProviderGitLab

// TermActive is a term with nothing to announce.
const TermActive TermState = coreent.TermActive

// TermExpiringSoon is a term whose end is within the product's notice.
const TermExpiringSoon TermState = coreent.TermExpiringSoon

// TermInGrace is a term that is over, and that still serves until Grant.GraceEndsAt.
const TermInGrace TermState = coreent.TermInGrace

// CodeNoLicence identifies a machine with no entitlement key at all.
const CodeNoLicence errs.Code = coreent.CodeNoLicence

// CodeRosterUnsigned identifies a roster carrying no valid vendor signature —
// the spoofing signal, since a substituted endpoint cannot produce one.
const CodeRosterUnsigned errs.Code = coreent.CodeRosterUnsigned

// CodeRosterStale identifies a roster that verified but whose window has closed.
const CodeRosterStale errs.Code = coreent.CodeRosterStale

// CodeRevoked identifies a subject absent from a roster that was itself valid.
const CodeRevoked errs.Code = coreent.CodeRevoked

// CodeLicenceExpired identifies a subject whose own term has closed.
const CodeLicenceExpired errs.Code = coreent.CodeLicenceExpired

// CodeKeyMismatch identifies a local key that does not match the published
// fingerprint.
const CodeKeyMismatch errs.Code = coreent.CodeKeyMismatch

// CodeRosterUnreachable identifies a check that could not decide either way. It
// is NOT a refusal, and a caller that treats it as one turns an outage into a
// revocation.
const CodeRosterUnreachable errs.Code = coreent.CodeRosterUnreachable

// CodeAmbiguousLicence identifies more than one identity on one machine, which
// no automatic choice can resolve safely.
const CodeAmbiguousLicence errs.Code = coreent.CodeAmbiguousLicence

// CodeCIUnverifiable identifies a CI run whose provenance could not be proven.
const CodeCIUnverifiable errs.Code = coreent.CodeCIUnverifiable

// CodeCIUnknownKey identifies a CI token signed by a key the issuer does not
// publish.
const CodeCIUnknownKey errs.Code = coreent.CodeCIUnknownKey

// CodeCINotEntitled identifies a CI account the roster does not cover.
const CodeCINotEntitled errs.Code = coreent.CodeCINotEntitled

// CodeNoPossession identifies a holder who could not prove possession.
const CodeNoPossession errs.Code = coreent.CodeNoPossession

// CodeClockRegressed identifies a clock behind the last signed document this
// machine verified — the anti-rollback ratchet.
const CodeClockRegressed errs.Code = coreent.CodeClockRegressed

// CodeUpdateRequired identifies a build below the floor the roster mandates.
const CodeUpdateRequired errs.Code = coreent.CodeUpdateRequired

// CodeProductInvalid identifies a Product whose origin list could not survive
// the day it is needed — see Product.Validate.
const CodeProductInvalid errs.Code = coreent.CodeProductInvalid

// CodeRosterNotCached identifies a machine with no cached roster to read a status
// from.
const CodeRosterNotCached errs.Code = coreent.CodeRosterNotCached

// CodeRosterCacheUnreadable identifies a cached roster file that cannot be read as
// one.
const CodeRosterCacheUnreadable errs.Code = coreent.CodeRosterCacheUnreadable

// The sixteen sentinels, re-exported so errors.Is answers on them. They are
// the SAME values core declares, not copies, so a caller may compare across the
// facade boundary; each also carries the matching Code above, so errs.HasCode
// and errors.Is are two ways of asking one question.
//
// None is annotated `error`, and that is deliberate. The annotation would erase
// the concrete type, and with it Code, Reason, Public and ExitCode — every one
// of which a consumer reads directly off the sentinel to render a message or
// exit a process. Without it they are reachable only through a type assertion
// to a type a consumer cannot name, since internal/kernel/errs is internal.
// pkg/v1/lock, pkg/v1/data/cache and pkg/v1/security/authz all declare theirs this way;
// this package shipped as the outlier, when it was pkg/v1/entitlement.
// TestTheSentinelsKeepTheirConcreteType
// fails the BUILD if the annotation comes back.
//
// A consumer that only needs ONE distinction needs this one: ErrRosterUnreachable
// says "cannot decide", and treating it as "decided no" turns an outage into a
// revocation.
var (
	// ErrNoLicense identifies a machine with no entitlement key at all.
	ErrNoLicense = coreent.ErrNoLicense

	// ErrRosterUnsigned identifies a roster carrying no valid vendor signature.
	ErrRosterUnsigned = coreent.ErrRosterUnsigned

	// ErrRosterStale identifies a roster that verified but no longer authorises:
	// its own window has closed, or a newer signed decision has superseded it.
	ErrRosterStale = coreent.ErrRosterStale

	// ErrRevoked identifies a subject absent from a roster that was itself valid.
	ErrRevoked = coreent.ErrRevoked

	// ErrLicenseExpired identifies a subject whose own term has closed.
	ErrLicenseExpired = coreent.ErrLicenseExpired

	// ErrKeyMismatch identifies a local key that does not match the published fingerprint.
	ErrKeyMismatch = coreent.ErrKeyMismatch

	// ErrRosterUnreachable identifies a check that could not decide either way.
	ErrRosterUnreachable = coreent.ErrRosterUnreachable

	// ErrAmbiguousLicense identifies more than one identity on one machine.
	ErrAmbiguousLicense = coreent.ErrAmbiguousLicense

	// ErrCIUnverifiable identifies a CI run whose provenance could not be proven.
	ErrCIUnverifiable = coreent.ErrCIUnverifiable

	// ErrCIUnknownKey identifies a CI token signed by a key the issuer does not publish.
	ErrCIUnknownKey = coreent.ErrCIUnknownKey

	// ErrCINotEntitled identifies a CI account the roster does not cover.
	ErrCINotEntitled = coreent.ErrCINotEntitled

	// ErrNoPossession identifies a holder who could not prove possession.
	ErrNoPossession = coreent.ErrNoPossession

	// ErrClockRegressed identifies a clock behind the last signed document this machine verified.
	ErrClockRegressed = coreent.ErrClockRegressed

	// ErrUpdateRequired identifies a build below the floor the roster mandates.
	ErrUpdateRequired = coreent.ErrUpdateRequired

	// ErrRosterNotCached identifies a machine with no cached roster to read a status from.
	ErrRosterNotCached = coreent.ErrRosterNotCached

	// ErrRosterCacheUnreadable identifies a cached roster file that cannot be read as one.
	ErrRosterCacheUnreadable = coreent.ErrRosterCacheUnreadable
)

// Identity is the machine's half of the proof. It aliases the core port.
type Identity = coreent.Identity

// BoundProver is Identity's sibling for the one claim the three methods cannot
// make: possession of the key the ROSTER authorised, rather than of whatever
// this machine holds when it is asked.
//
// Implement it when your key custody can bind, and the verifier will prefer it:
//
//	func (k *MyKeys) ProvePossessionFor(subject, authorised string) error
//
// Without it the engine asks Fingerprint what you present, compares that answer
// itself, and then asks ProvePossession — so material replaced between the two
// calls is signed for, and the strongest thing an implementation can do unaided
// is notice that something changed without learning what it should have been.
//
// It is a SIBLING rather than a parameter on ProvePossession because Identity is
// published through this alias and Go satisfies interfaces structurally: widening
// it would break every implementation at compile time with no deprecation window,
// and would not even guarantee the binding — an implementation can accept the
// parameter and ignore it. ADR 0039, ADR 0040 §4, ADR 0092.
//
// An Identity that does not implement this is fully supported and unchanged. The
// window stays open for it, which is said here rather than left to be found.
type BoundProver = coreent.BoundProver

// PreviousOfferer is Identity's sibling for a machine that is replacing its key: the
// roster still names the old one until the vendor publishes the new one.
//
// Implement it to offer the key you replaced, and the verifier will accept it as
// long as the roster names it:
//
//	func (k *MyKeys) OfferPrevious(subject string) (previous entitlement.Identity, ok bool)
//
// The current key always comes first. The previous one is asked for only when the
// roster publishes another fingerprint than the current key's, it is held to the
// same proof, and Grant.PreviousKey then says so. Without this interface nothing
// changes. Keeping the old key until the roster has caught up, and removing it
// afterwards, is yours. ADR 0272.
type PreviousOfferer = coreent.PreviousOfferer

// MessageSigner is Identity's sibling for a proof somebody else has to check: it
// signs a message and returns the public key beside the signature.
//
// Implement it to have [Service].WithEndpoint ask an access point about this machine:
//
//	func (k *MyKeys) SignMessage(subject string, message []byte) (public, signature []byte, err error)
//
// Without it the access point is never asked. An answer kept from an earlier identity
// still counts, and only leaving out WithEndpoint ends that. The identity of
// framework/connectors/ssh implements it for ed25519 keys. ADR 0276.
type MessageSigner = coreent.MessageSigner

// Roster is a published, vendor-signed entitlement roster.
type Roster = coreent.RosterValue

// Subject is one entry in a roster: an identity and what it is entitled to.
type Subject = coreent.SubjectValue

// Floor is one raise of the version floor in a roster: the version, and when it became
// the minimum. [UpdateRequiredError].Since is read from these (ADR 0277).
type Floor = coreent.FloorValue

// CIEntitlement is a roster's seat for a continuous-integration account.
type CIEntitlement = coreent.CIEntitlementValue

// CIAccount is the account a CI seat was granted to, in Grant.CI: which forge,
// which host and which id. Its Key is the roster key that covers it.
type CIAccount = coreent.CIAccountValue

// Grant is a verified entitlement, with the deadline past which it must be
// re-verified and whether it was decided offline.
//
// Read Deadline() rather than the NotAfter field when you intend to ACT on the
// deadline: NotAfter's zero value means "no deadline was computed" — the shape a
// grant seeded from a bare timestamp carries — and the method resolves the
// fallback the field cannot express. Expired(now) is the same question asked the
// other way round, and the two are one rule by construction.
//
// Honouring it is YOURS. See the package comment.
type Grant = coreent.GrantValue

// Rights is the list of rights signed for a license, in Grant.Rights, or that none was
// signed. Ask [Grant].HasRight for one; Names gives them all, and says whether there is a
// list. The names are the vendor's and the product's: nothing here knows one. ADR 0281.
type Rights = coreent.RightsValue

// TermState says where a license's term stands, in Grant.State and Status.State: active,
// expiring soon by the notice [Service].WithExpiryNotice sets, or in the grace its
// vendor signed. It is for telling the user; the deadline alone bounds a grant. ADR 0280.
type TermState = coreent.TermState

// Status is what the last cached roster says of the key this machine names, as
// Service.CachedStatus reports it: the subject, its own term, the roster's signed
// dates and the version it requires.
//
// It is for showing, not for gating. The service read it without a request and
// without a possession proof, so it is not a [Grant] and never stands in for one:
// Verify stays the only gate. What the methods of your [Identity] do on the way is
// yours. ExpiresAt is zero for a license with no end date. ADR 0273.
type Status = coreent.StatusValue

// Origin is one place a roster is published.
type Origin = coreent.OriginValue

// Product names the vendor whose roster this binary trusts. It aliases the
// service type: these are one engine's construction parameters (ADR 0074).
type Product = svcent.ProductValue

// Service verifies entitlement. It aliases the service handle (ADR 0074).
type Service = svcent.Service

// New returns a verifier for the given identity, vendor key and product.
//
// One anchor, which is the one-element list NewWithAnchors takes — not a second
// representation of the same thing, so no path can disagree with the multi-anchor
// one about what a single key means.
func New(identity Identity, vendor []byte, product *Product) *Service {
	//: delegate verbatim to the service implementation.
	return svcent.NewService(identity, vendor, product)
}

// NewWithAnchors returns a verifier that accepts SEVERAL vendor keys, in the
// order given, so a signing key can be rotated in band.
//
// It takes identity, the machine's half of the proof; anchors, the ed25519 public
// keys the binary links in, most-current first; and product, the vendor-specific
// facts. A roster is authentic when it verifies against ANY of the anchors, which
// is what lets a vendor publish under a new key while installations carrying only
// the old one keep working — neither side has to be updated first.
//
// # What it costs, said here rather than only in the ADR
//
// Every anchor on the list is a key whose compromise is ACCEPTED while it is
// listed, so this is strictly more surface than New's single key. What bounds it
// is that the list is ordered, capped, and a BUILD decision: nothing at runtime
// can extend it — not a roster field, not an environment variable, not the cache
// — and a key leaves the list the way it entered, by shipping a build without it.
// Past the cap the tail is dropped and a line is logged, because a build mistake
// answered by refusing every verification would take a product down over a
// misconfiguration.
//
// An EMPTY list is not a way to disable the signature check: every document is
// then refused with ErrRosterUnsigned, since with no anchor no signature can be
// valid.
//
// Service.WithAnchors sets the same list on a verifier already built, which is
// what a test or a build assembling its anchors from elsewhere reaches for.
func NewWithAnchors(identity Identity, anchors [][]byte, product *Product) *Service {
	//: delegate verbatim to the service implementation.
	return svcent.NewServiceWithAnchors(identity, anchors, product)
}

// Bundle is the one-document roster form: the raw roster and its detached
// signature in a single object, because two documents cannot be fetched
// atomically. It aliases the service type (ADR 0074) — a caller BUILDS one to
// serve or to cache, which is why it is public at all.
type Bundle = svcent.BundleValue

// Getter performs the roster HTTP GETs. A consumer substitutes it to exercise
// the admission logic without a network, which is the only way to test a
// refusal path that depends on what an origin answered.
type Getter = svcent.Getter

// BearerFetch performs the one request a [Service] makes with a credential:
// the GitHub Actions ID-token mint on the CI path, which sends the runner's
// bearer token. It is a function rather than a [Getter] method because the
// roster fetch must never carry one.
//
// [Service].WithBearerFetch replaces the default, and only a test should need
// to: the default refuses every redirect, so the runner's credential cannot be
// forwarded to a destination nobody vouched for, and a replacement takes that
// duty on. It aliases the service type (ADR 0074).
type BearerFetch = svcent.BearerFetch

// Endpoint names an access point a [Service] asks before it reads a roster, and the
// keys that sign its answers. [Service].WithEndpoint takes it; none is asked by default.
//
// A signed answer about this machine decides, a refusal included. No answer, or one
// without a signature that counts, is never a refusal: the last answer signed is used,
// then the roster. A kept active answer serves for a day at most. A kept refusal does
// not expire: it gives way to a later answer, or to a roster signed strictly after it
// that lists the machine, so publish rosters drawn from the same state as the access
// point.
//
// Call Validate in your own suite, since a wrong address reads as an access point that
// does not answer. ADR 0276.
type Endpoint = svcent.EndpointValue

// EndpointFetch performs one request to an access point, for [Endpoint].Fetch.
//
// Only a test should need one. The default follows no redirect and gives up after
// three seconds, and a replacement takes both duties on.
type EndpointFetch = svcent.EndpointFetch

// RoughtimeServer is one Roughtime server a [Service] may ask for a signed
// statement of the current time, and the ed25519 key its answer must be signed
// with: the key, not the address, is the whole trust decision.
//
// [Service].WithTimeServers takes the list. The check is off by default, and
// ADVISORY: a server that does not answer, or whose answer does not verify, is
// no signal and the verification carries on, while one that answers verifiably
// and disagrees with the local clock by more than five minutes, widened by its
// own stated uncertainty, refuses with [ErrClockRegressed]. No server ships with
// the SDK: this client has been checked against its own test fixture and never
// against a live server, so adding one is a decision for whoever can watch it
// verify a real answer. It aliases the service type (ADR 0074).
type RoughtimeServer = svcent.RoughtimeServerValue

// UpdateRequiredError carries the two versions a version-floor refusal is
// about. It exists as a TYPE rather than a message because a caller that cannot
// read the required version out of the refusal re-runs the upgrade, gets the
// same refusal, and loops forever.
//
// A refusal Verify returns also says what the version kept from being granted:
// Grant, or GrantErr when the machine is not entitled either (ADR 0271).
// Neither authorises anything, and errors.Is answers [ErrUpdateRequired] alone.
type UpdateRequiredError = svcent.UpdateRequiredError

// NewWithGetter returns a verifier whose roster fetches go through client.
//
// It takes client, the HTTP surface the roster is fetched over; identity, the
// machine's half of the proof; vendor, the ed25519 public key the binary links
// in; and product, the vendor-specific facts — a nil product uses the
// documented fallbacks.
func NewWithGetter(client Getter, identity Identity, vendor []byte, product *Product) *Service {
	//: delegate verbatim to the service implementation.
	return svcent.NewServiceWithGetter(client, identity, vendor, product)
}

// RequiresUpdate reports whether current is below the floor a roster mandates.
//
// It takes the running build's version and the minimum the roster requires —
// an empty floor requires nothing — and reports whether the build is below it.
func RequiresUpdate(current, floor string) bool {
	//: delegate verbatim to the service implementation.
	return svcent.RequiresUpdate(current, floor)
}

// RightsOf builds a list of rights, for a consumer's own tests.
//
// It takes names, the rights to list. With none it is the list that grants nothing, which
// is not the zero [Rights], where no list was signed and everything is granted.
func RightsOf(names ...string) Rights {
	//: delegate verbatim to the core value.
	return coreent.NewRightsValue(names...)
}

// UpdateRefusal builds the typed refusal for a build below the roster's floor.
//
// It takes the running build's version and the minimum the roster requires, and
// returns an *UpdateRequiredError carrying both.
func UpdateRefusal(current, floor string) error {
	//: delegate verbatim to the service implementation.
	return svcent.UpdateRefusal(current, floor)
}
