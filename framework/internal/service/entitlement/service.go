package entitlement

import (
	"io"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/kitsunium/sdk/internal/kernel/errs"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
	"github.com/kitsunium/sdk/pkg/v1/lock"
)

// maxArtefactBytes caps each roster artefact. The endpoint is untrusted by
// construction, so an unbounded read hands it a memory-exhaustion lever; a
// roster of thousands of subjects still fits far inside this.
const maxArtefactBytes int64 = 4 << 20

// fetchTimeout bounds ONE attempt at ONE origin. It is short on purpose:
// with several origins tried in turn, a generous per-origin timeout stacks
// into a wait no user would sit through, and a black-holed endpoint is far
// better abandoned than waited on. The overall bound is this times the
// number of origins, which is what makes adding an origin cheap.
const fetchTimeout time.Duration = 3 * time.Second

// Getter performs the roster HTTP GETs. Injected so tests exercise the
// admission logic without a network.
type Getter interface {
	// Get retrieves a URL.
	Get(url string) (*http.Response, error)
}

// BearerFetch performs the one request in this package that carries a
// credential.
//
// A function rather than an interface: only this request needs an
// Authorization header, and widening Getter would put a bearer parameter on
// the roster fetch, which must never send one. Naming it as a single-method
// interface would also force the -er form of GetWithBearer, which is not a
// word.
type BearerFetch func(url, bearer string) (resp *http.Response, err error)

// Service verifies entitlement.
//
// It DOES keep the last bundle it authenticated, which reverses half of an
// earlier decision — "it holds no cached roster on purpose: a disk cache able
// to authorize would let a frozen file (or a frozen clock) keep a revoked
// subject running forever". The frozen file is answered: the cached bytes go
// back through ParseBundle on every read, so a frozen copy stops authorising
// at its own ExpiresAt, at most coreent.RosterLifetime after it was signed. The frozen
// clock is not answered and cannot be, here or anywhere else in an offline
// binary — it was not answered before the cache existed either. cache.go
// carries the full argument, next to the code it justifies.
type Service struct {
	// client performs the roster fetches.
	client Getter
	// identity is how this machine proves who it is. A port, because the one
	// implementation that reads ssh key material needs a vendor dependency
	// this module bans — see core/entitlement's package comment.
	identity coreent.Identity
	// anchors are the vendor keys this verifier accepts, in the order the
	// build declared them. A roster is authentic when it verifies against ANY
	// of them, which is what gives a key rotation a path in band; the list is
	// bounded and nothing at runtime can extend it, which is what keeps the
	// surface it costs a decision rather than a default. anchors.go carries
	// the argument, next to the code that applies it.
	anchors [][]byte
	// origins is where the roster is looked for, in order. Held on the
	// Service rather than read from the package global so a test can point
	// it at a stub server without touching process-wide state.
	origins []coreent.OriginValue
	// product names the vendor whose roster this Service trusts, and scopes
	// the cache, the CI audience and the enrolment URL. It carries what the
	// source implementation kept as package constants.
	product *ProductValue
	// version is this binary's own version, compared against the roster's
	// mandatory-update floor. Empty disables the check, which is what a
	// caller that has no version to declare gets.
	version string
	// expiryNotice is how long before the end of a term it is said to be near. Zero,
	// which every constructor gives, says nothing.
	expiryNotice time.Duration
	// bearerFetch performs the one request that carries a credential: the
	// Actions token mint. Held on the Service so a test can exercise the CI
	// path without a network, and so the redirect-refusing default is what
	// production gets without every caller having to remember it.
	bearerFetch BearerFetch
	// cacheDir is where the last authenticated bundle is kept, or "" to
	// disable the offline fallback entirely. Only NewService fills it: a
	// Service built around an injected getter must not reach a real
	// filesystem unless a test says so.
	cacheDir string
	// cacheLockMu serialises the construction of cacheLock, which several
	// goroutines can reach at once through the first verification.
	cacheLockMu sync.Mutex
	// cacheLockFor is the directory cacheLock was built for, so retargeting a
	// Service with WithCache rebuilds the guard instead of keeping one scoped
	// to a directory nobody is using. The empty string means "never built".
	cacheLockFor string
	// cacheLock serialises the cache directory against every other goroutine
	// here and every other process on this machine, or is nil when no such
	// lock is available. See cache_lock.go for what nil costs.
	cacheLock lock.Locker
	// markFloorMu guards markFloor. Separate from cacheLockMu because the two
	// are held for different reasons and one of them wraps a constructor.
	markFloorMu sync.Mutex
	// markFloor is the newest document THIS PROCESS has authenticated, whether
	// or not it managed to install it. The cached bundle is still the durable
	// mark; this bounds it from below for as long as the process lives,
	// because an install that stood down or failed does not un-authenticate
	// the bytes that got it here. See raiseMarkFloor.
	//
	// A full markRecord and not an instant: the digest is what separates two
	// statements signed at the same moment, and without it the floor could
	// only refuse a document that is strictly older — leaving the case the
	// disk comparison already refuses unrefused here.
	markFloor markRecord
	// verifiedMu guards verifiedRaw and verifiedMark, which a reader may ask
	// for while a verification replaces them.
	verifiedMu sync.Mutex
	// verifiedRaw is the bundle LastVerifiedBundle hands out, or nil before the
	// first accepted roster. Kept apart from the cache file, which a directory
	// that cannot be written or a guard held elsewhere leaves absent or stale.
	verifiedRaw []byte
	// verifiedMark is what verifiedRaw proves about time, so neither an older
	// roster nor another statement signed at the same instant replaces it.
	verifiedMark markRecord
	// timeServers are the Roughtime servers consulted to corroborate the
	// local clock. Empty disables the check, which is what committed source
	// ships and what every test constructor gets: a Service must not reach
	// the network for time unless somebody asked it to.
	timeServers []RoughtimeServerValue
	// endpoint is the access point asked before the roster. Its zero value, which
	// every constructor gives, asks nobody.
	endpoint EndpointValue
	// keptMu guards keptRaw, for the reason verifiedMu guards verifiedRaw.
	keptMu sync.Mutex
	// keptRaw is the last answer of the access point that decided, as it came, by
	// subject, or nil. It is authenticated again each time it is read, like the cache's
	// copy.
	keptRaw map[string][]byte
}

// WithTimeServers points the clock corroboration at a set of Roughtime servers,
// or disables it with an empty list.
//
// Separate from the constructor because it is off by default and because the
// list is a trust decision — each entry pins a public key — that belongs to
// whoever assembled the binary rather than to this package.
func (s *Service) WithTimeServers(servers []RoughtimeServerValue) *Service {
	s.timeServers = servers
	//: Return the receiver so construction reads as one expression.
	return s
}

// WithBearerFetch replaces the transport used for the Actions token mint.
//
// Only a test should need this. The default refuses redirects, which is what
// keeps the runner's credential from being forwarded to a destination
// checkTokenURL never vouched for.
func (s *Service) WithBearerFetch(fetch BearerFetch) *Service {
	s.bearerFetch = fetch
	//: Return the receiver so construction reads as one expression.
	return s
}

// WithOrigins replaces the publication points this verifier will try.
//
// It changes WHERE the roster is looked for and nothing about whether the
// answer is believed: authority comes from the vendor signature, never from the
// origin that served the bytes, so pointing this at a hostile endpoint gains
// that endpoint nothing — it can serve whatever it likes and still cannot forge
// the anchor. That is what makes the setter safe to expose at all.
//
// An empty list is a construction error rather than a way to disable the fetch,
// and currentRoster says so rather than reporting an unreachable roster nobody
// asked for.
func (s *Service) WithOrigins(origins []coreent.OriginValue) *Service {
	s.origins = origins
	//: Return the receiver so construction reads as one expression.
	return s
}

// WithVersion records the binary's own version so Verify can apply the
// roster's mandatory-update floor.
//
// It is a separate call rather than a constructor parameter because
// pkg/license must not import the command package that owns the version
// string, and because a caller with nothing to declare — a test, a tool
// embedding the check — should not have to invent one.
func (s *Service) WithVersion(version string) *Service {
	s.version = version
	//: Return the receiver so construction reads as one expression.
	return s
}

// WithExpiryNotice sets how long before the end of a license's term a verification says
// that the end is near, in Grant.State and Status.State.
//
// It is what the product wants to announce, so it comes from the build. Zero, the
// default, and a negative notice announce nothing. It changes no decision and no
// deadline, and a grace is reported without it.
func (s *Service) WithExpiryNotice(notice time.Duration) *Service {
	s.expiryNotice = notice
	//: Return the receiver so construction reads as one expression.
	return s
}

// WithAnchors replaces the vendor keys this verifier accepts.
//
// It takes the full ORDERED list and does not add to what the constructor
// recorded: an additive setter would make the order depend on the call sequence,
// and the order is the build's statement of which anchor is current. The list
// the caller passes is the list, and the constructor's key is not implicitly
// first in it.
//
// A separate call rather than a parameter on every constructor because the
// single-key form is the common one and must keep reading as it does; this is
// what a test, or a build assembling its anchors from somewhere other than a
// constant, reaches for. NewServiceWithAnchors is the production spelling.
//
// An empty list is not a way to disable authentication: parseBundleAnyAnchor
// refuses every document with coreent.ErrRosterUnsigned, because with no anchor
// no signature can be valid.
func (s *Service) WithAnchors(anchors [][]byte) *Service {
	s.anchors = anchorList(anchors)
	//: Return the receiver so construction reads as one expression.
	return s
}

// NewService builds a verifier over the caller's ssh directory.
//
// One anchor, which is the single-key form every caller had before rotation was
// possible: it is the one-element list and not a second representation, so no
// path in this package can disagree with the multi-anchor one about what a
// single key means.
func NewService(identity coreent.Identity, vendor []byte, product *ProductValue) *Service {
	//: One key is one list. A nil vendor stays a one-element list holding a
	//: malformed key — NOT an empty list — so it keeps drawing the refusal it
	//: always drew, naming key_bytes rather than an absent anchor.
	return NewServiceWithAnchors(identity, [][]byte{vendor}, product)
}

// NewServiceWithAnchors builds a verifier that accepts several vendor keys, in
// the order given.
//
// This is what a build in the middle of a key rotation links in: the key being
// retired and the key replacing it, so rosters signed by either are authentic
// here while installations carrying only one of them keep working. See anchors.go
// for the rotation this opens and for the surface it costs.
func NewServiceWithAnchors(identity coreent.Identity, anchors [][]byte, product *ProductValue) *Service {
	//: Callers get a ready verifier with a bounded HTTP client and the
	//: offline fallback armed. Defaulting it HERE rather than at each call
	//: site is what keeps the gate, the daemon watchdog and `license status`
	//: from disagreeing about whether this machine has a grace window.
	return &Service{
		// A net/http client over http.DefaultTransport, and deliberately not
		// pkg/v1/net/client, which ADR 0158 §2 names: the guarded transport sets
		// no Proxy, so a roster fetch through it ignores HTTP(S)_PROXY and
		// NO_PROXY — measured, it dialled the origin directly where this one
		// went through the proxy — and a licence check that cannot leave a
		// network through its proxy refuses every customer behind one.
		client:      &http.Client{Timeout: fetchTimeout},
		identity:    identity,
		anchors:     anchorList(anchors),
		product:     product,
		origins:     product.PublishedOrigins(),
		bearerFetch: DefaultBearerFetch,
		cacheDir:    product.DefaultCacheDir(),
		timeServers: RoughtimeServers,
	}
}

// NewServiceWithGetter builds a verifier over an injected getter.
func NewServiceWithGetter(client Getter, identity coreent.Identity, vendor []byte, product *ProductValue) *Service {
	//: Callers get a verifier whose network layer they control.
	return &Service{client: client, identity: identity, anchors: anchorList([][]byte{vendor}), product: product, origins: product.PublishedOrigins(), bearerFetch: DefaultBearerFetch}
}

// NewServiceWithOrigins builds a verifier over an injected getter and an
// explicit origin list, so a test can exercise the fallback order — which
// origin wins, and what happens when the first few are unusable — without
// naming production endpoints.
func NewServiceWithOrigins(client Getter, identity coreent.Identity, vendor []byte, origins []coreent.OriginValue) *Service {
	//: Callers get a verifier whose network layer AND publication points
	//: they control.
	return &Service{client: client, identity: identity, anchors: anchorList([][]byte{vendor}), origins: origins, bearerFetch: DefaultBearerFetch}
}

// Verify performs a full cold verification: fetch, authenticate, match, and
// prove possession. Every call reaches for the network first — this is the
// path a fresh process takes — and when no origin answers it falls back to the
// last bundle this machine authenticated, which is refused by the same
// signature and window rules that would refuse it over HTTPS. A machine that
// has never fetched one successfully still cannot start.
//
// The ORDER below is load-bearing, and neither the offline fallback nor the
// clock ratchet disturbs it. The ratchet runs FIRST, before anything reads a
// date: a function that is about to compare four deadlines against the local
// clock should establish that the clock has not been moved before it starts,
// not after. The
// mandatory-update floor wins over the subject lookup on purpose: an
// out-of-date binary must be told to upgrade whether or not its licence is
// also in order, and the upgrade path is the same either way. The lookup still
// runs, and the refusal carries its answer (UpdateRequiredError). Because the
// cached roster is substituted inside currentRoster rather than around it,
// that floor applies to a cached document exactly as it does to a fetched one
// — which is what stops an out-of-date binary from skipping it by going
// offline, including by going offline with a copy in hand.
func (s *Service) Verify(now time.Time) (grant coreent.GrantValue, err error) {
	//: Outside CI an absent key is both the likeliest answer and the most
	//: useful one, and saying it costs no network round trip. Inside CI it is
	//: not an answer at all yet: a runner is not expected to hold a key, so
	//: the seat is what decides, and the discovery failure is only reported
	//: if that path does not work out either.
	subject, discoverErr := s.identity.Discover()
	//: Refuse early only when there is no CI path to try.
	if discoverErr != nil && s.provider() == ciNone {
		//: Propagate the absent-licence case.
		return coreent.GrantValue{}, discoverErr
	}

	//: Before any timestamp is trusted, doubt the thing that produces them.
	//: Every deadline below is compared against a clock the holder owns, so a
	//: clock that has moved backwards past the newest instant the vendor has
	//: ever signed to this machine is refused here rather than believed for
	//: the rest of the function.
	if clockErr := s.checkClockAndTime(now); clockErr != nil {
		//: Propagate the regressed clock; setting it is what resolves this.
		return coreent.GrantValue{}, clockErr
	}

	//: Asked while the roster is read, and nil without an access point. The roster
	//: is needed all the same: it holds the floor, and the fallback has to be
	//: fresh. Together they cost the slower of the two, not their sum.
	under := s.openExchange(subject)
	roster, offline, rosterErr := s.currentRoster(now)
	answered := s.consultEndpoint(under, subject, now)
	//: A roster we cannot authenticate leaves us unable to decide, unless a
	//: signed answer about this machine did.
	if rosterErr != nil {
		//: Propagate that answer, or the unreachable, forged or stale roster.
		return answered.withoutRoster(rosterErr)
	}

	//: Which of the entitlements answers is a decision of its own, and
	//: keeping it out of here is what leaves this function as the ORDER —
	//: which is the part that is load-bearing.
	authorised, authErr := s.settle(answered, roster, subject, discoverErr, now)
	//: Recorded in ONE place, on whichever grant the roster gave, so a CI seat
	//: and a device grant can never disagree about where the roster came from.
	//: The access point's grant says it of its own answer.
	if authErr == nil && !authorised.Endpoint {
		authorised.Offline = offline
	}

	//: The floor is carried by the same signed document, so an out-of-date
	//: binary cannot skip it by going offline nor forge its way past it. It is
	//: judged BEFORE the authorisation's own error is returned: a build below
	//: the floor is told to update whatever else is wrong, and what else is
	//: wrong travels inside that refusal.
	if RequiresUpdate(s.version, roster.RequiredVersion) {
		since := floorSince(s.version, roster.Floors)
		//: Name both versions, since when, and what the version kept from being granted.
		return coreent.GrantValue{}, floorRefusal(s.version, roster.RequiredVersion, since, authorised, authErr)
	}
	//: Propagate whatever refused.
	if authErr != nil {
		//: Refused.
		return coreent.GrantValue{}, authErr
	}
	//: Entitled.
	return authorised, nil
}

// settle lets the access point's answer decide when it stands beside this roster, and
// the roster decide otherwise.
func (s *Service) settle(answered *endpointVerdict, roster *coreent.RosterValue, subject string, discoverErr error, now time.Time) (grant coreent.GrantValue, err error) {
	//: The first in the order that says something of this machine.
	if answered.decides(roster) {
		//: Entitled, or refused by a signature.
		return answered.grant, answered.refusal
	}
	//: The roster's own answer.
	return s.authorise(roster, subject, discoverErr, now)
}

// authorise resolves the two ways a roster can entitle this process: a proven
// CI run, which costs no device seat, or the enrolled identity.
//
// discoverErr is carried in rather than re-derived because Verify deliberately
// DEFERS it: outside CI an absent key refuses immediately, but inside Actions a
// runner is not expected to hold one, so the seat is allowed to answer first
// and the discovery failure is only reported if it does not.
func (s *Service) authorise(roster *coreent.RosterValue, subject string, discoverErr error, now time.Time) (grant coreent.GrantValue, err error) {
	//: A proven CI run costs no device seat, so it is tried first.
	ciGrant, ciErr := s.ciSeat(roster, now)
	//: Authorised without spending a seat.
	if ciErr == nil {
		//: Entitled as CI.
		return ciGrant, nil
	}
	//: A failure here is normally NOT a refusal — a runner that also holds a
	//: device key must still be able to use it, so it falls through. The one
	//: exception is a roster that says otherwise, which is the only place
	//: "this run must be authorised as CI" can be stated without letting the
	//: party being checked state it.
	inCI := s.provider() != ciNone
	if ciRefusalIsFinal(roster, inCI) {
		//: The vendor required a seat and there is none.
		return coreent.GrantValue{}, ciErr
	}

	//: No CI seat, so an identity is required after all.
	if discoverErr != nil {
		//: Propagate the absent-licence case, naming the CI half too when
		//: there was one: on a runner, "no licence key found" on its own
		//: sends an operator to `license create` on a machine that will never
		//: hold a key.
		return coreent.GrantValue{}, ciContext(discoverErr, ciErr, inCI)
	}

	//: Matching then proving is what turns a published key into an identity.
	matched, matchErr := s.matchSubject(roster, subject, now)
	//: Propagate the revocation, mismatch or possession failure.
	if matchErr != nil {
		//: Refused; same reasoning as above for the CI annotation.
		return coreent.GrantValue{}, ciContext(matchErr, ciErr, inCI)
	}

	//: Carry the deadline, not just the instant: a daemon aging against
	//: VerifiedAt alone kept serving past the roster window that authorised
	//: it, and past the subject's own term. Both bounds are known right
	//: here and nowhere else, so this is where they have to be recorded.
	return coreent.GrantValue{
		Subject:    subject,
		VerifiedAt: now,
		NotAfter:   coreent.GrantDeadline(now, roster.ExpiresAt, matched.term.EndsAt()),
		//: Which of the machine's keys the roster names, for the operator.
		PreviousKey: matched.previous,
		State:       matched.term.State(now, s.expiryNotice),
		ExpiresAt:   matched.term.ExpiresAt,
		GraceEndsAt: matched.term.GraceEndsAt,
	}, nil
}

// currentRoster fetches and authenticates the published roster, trying each
// origin until one yields a roster that both verifies and is still inside
// its window, and falling back to the last one this machine authenticated
// when no origin can be reached.
//
// "First that answers" would be wrong: an origin whose publisher has stalled
// still serves a perfectly well-signed roster whose window has closed, and
// taking it would refuse a licence the next origin would have approved. So a
// stale or forged answer is treated exactly like an unreachable one — move
// on — and only the last failure is reported if every origin fails.
//
// A SUPERSEDED answer joins that list, and the reason it has to is the same one:
// a mirror running behind serves a genuine roster older than one this machine has
// already accepted, and rosterFrom refuses it so it cannot undo that decision.
// Failing outright there would turn one lagging mirror into a refused licence.
//
// # The limit of the fallback, stated rather than discovered
//
// The loop moves on when an origin fails to produce a USABLE DOCUMENT, and never
// when the document it produced fails to produce a GRANT. So the first origin
// that serves a roster which verifies, is in window and is not a replay ENDS the
// search — including when that roster entitles nobody at all. A publisher that
// ships an empty `subjects` map to one mirror therefore revokes every machine
// reading that mirror, and a second mirror still holding the correct roster is
// never consulted. Test_Service_currentRoster_stopsAtTheFirstUsableRoster pins
// exactly that, so the limit cannot move without somebody meaning it to.
//
// This is deliberate and it is NOT a claim that the behaviour is ideal. The
// alternative — continue until an origin authorises — is the mirror-image defect
// and a far worse one: it would let any configured endpoint veto a revocation by
// serving an older roster that still lists the machine, which defeats the one
// thing the scheme exists to do. The narrower variant, "continue when the roster
// entitles nobody", is not the client's to assume either: an authentic empty
// roster IS a vendor statement that nobody is entitled — a pulled release, a
// discontinued product — and reading it as a publication fault instead is a
// statement only the vendor is entitled to make. The same argument CIRelaxed
// settled: it would have to travel in the signed roster, as a field that says
// "an empty roster means I broke", and adding one is a product decision rather
// than a repair. Until that field exists the first usable roster decides, and
// re-signing is what corrects a publisher's mistake.
//
// The second result says which of the two answered. It is not a permission
// level: an offline roster passed the identical checks, and everything
// downstream — the update floor, the CI seat, the subject match, the grant
// deadline — is applied to it unchanged. It exists so the refusal, the grant
// and the operator staring at either can say where the answer came from
// instead of a cached roster being indistinguishable from a fresh one.
func (s *Service) currentRoster(now time.Time) (roster *coreent.RosterValue, offline bool, err error) {
	//: An empty origin list is a construction error, not a network one; say
	//: so rather than reporting an unreachable roster nobody ever asked for.
	if len(s.origins) == 0 {
		//: Refuse with a cause an operator can act on.
		return nil, false, refuse(coreent.ErrRosterUnreachable,
			errs.String("condition", "no publication point was configured, so nothing was ever fetched"))
	}

	var lastErr error
	//: Try each publication point in turn; the first usable roster wins.
	for _, origin := range s.origins {
		candidate, originErr := s.rosterFrom(origin, now)
		//: A roster that verified and is in-window ends the search.
		if originErr == nil {
			//: Authorised by this origin.
			return candidate, false, nil
		}
		//: Name the origin so a total failure says which endpoints were
		//: tried and how each one failed.
		lastErr = annotate(originErr, errs.String("origin", origin.Name))
	}

	//: No origin answered. A bundle this machine already authenticated is
	//: not a lower bar — it is the same signed document, re-read through the
	//: same ParseBundle, and refused by the same window rules.
	if cached, cacheErr := s.cachedRoster(now); cacheErr == nil {
		//: Authorised by the cache, and said so.
		return cached, true, nil
	}

	//: Report the NETWORK failure, not the cache one. The cache is the
	//: fallback: an operator told "no cached roster at ~/.cache/..." would be
	//: sent to fix the wrong thing, when what actually happened is that two
	//: publication points were unreachable AND no usable copy was on hand.
	return nil, false, lastErr
}

// rosterFrom fetches and authenticates the roster from one origin.
//
// One GET, not two. The roster and its signature travel in a single bundle
// precisely so they cannot arrive out of step: served as separate objects
// they were cached independently for five minutes each, and a new signature
// over an old roster is indistinguishable from a forgery — a correct client
// refusing a correct roster, with the scheme's most alarming error, for
// roughly 8% of all wall-clock time.
func (s *Service) rosterFrom(origin coreent.OriginValue, now time.Time) (roster *coreent.RosterValue, err error) {
	raw, fetchErr := s.fetch(origin.BundleURL)
	//: A bundle we cannot read leaves us unable to decide; refuse.
	if fetchErr != nil {
		//: Propagate the unreachable case.
		return nil, fetchErr
	}
	//: Decoding, authentication and freshness all happen before any field is
	//: trusted.
	parsed, parseErr := parseBundleAnyAnchor(raw, s.anchors, now)
	//: Nothing worth keeping: forged, stale, or not a bundle at all.
	if parseErr != nil {
		//: Propagate the refusal.
		return nil, parseErr
	}

	//: Keep the bytes HERE, at the one moment they are known to be the
	//: vendor's and known to be in-window — and keep them whether or not the
	//: subject match that follows succeeds, because a roster that revoked
	//: this machine is exactly the roster the next offline start should read.
	//:
	//: This is ALSO where the document is judged against what this machine
	//: already knows, and the two are one call because they are one decision:
	//: the mark is the cached bundle, so comparing against it and replacing it
	//: cannot be separated without a window in between. The refusal comes back
	//: BEFORE the version floor and before the subject match, so a replayed
	//: roster cannot talk either of them out of a conclusion already reached —
	//: and it comes back as an ordinary origin failure, so currentRoster moves
	//: to the next publication point instead of giving up.
	if markErr := s.rememberRoster(raw); markErr != nil {
		//: Propagate the replay refusal; the origin loop continues past it.
		return nil, markErr
	}
	//: Past the last refusal, so these bytes may be handed on.
	s.keepVerifiedBundle(raw)
	//: Authenticated, fresh, not superseded, and remembered.
	return parsed, nil
}

// subjectMatch is what the roster and this machine agree on for one subject,
// before anything has been proven.
type subjectMatch struct {
	// record is the roster's entry for the subject.
	record coreent.SubjectValue
	// term is what that entry's dates say.
	term coreent.TermValue
	// holder is the identity whose fingerprint that entry publishes.
	holder coreent.Identity
	// previous is whether holder is the key this machine is replacing rather
	// than the one it presents first.
	previous bool
}

// matchSubject checks the local key against what the roster publishes for
// this subject, rejects a subject whose own term has closed, then requires a
// fresh possession proof. Order matters: the cheap comparisons run before the
// signing round trip.
func (s *Service) matchSubject(roster *coreent.RosterValue, subject string, now time.Time) (matched subjectMatch, err error) {
	matched, identifyErr := s.identify(roster, subject, now)
	//: Nothing to prove for a subject the roster refuses or a key it does not name.
	if identifyErr != nil {
		//: Propagate the refusal.
		return subjectMatch{}, identifyErr
	}
	//: Possession is the last gate and the one that makes publication safe:
	//: without it a caller holds only material the roster hands to everyone.
	//: The fingerprint the roster AUTHORISED is handed over with the request,
	//: so an implementation that can bind the proof to it does not have to
	//: infer it from the call above.
	if proveErr := provePossession(matched.holder, subject, matched.record.Fingerprint); proveErr != nil {
		//: Holding the published half proves nothing; refuse.
		return subjectMatch{}, matched.proofRefusal(subject, proveErr)
	}
	//: Hand back the roster's record so the caller can bound the grant by
	//: this subject's own term as well as by the roster's window.
	return matched, nil
}

// proofRefusal words the refusal of a key that matched and was not proven.
//
// The current key's is the identity's own, unchanged. A previous key's is always
// ErrNoPossession: an identity whose private half is gone may answer "no
// license", or "mismatch" when the material moved, and neither is true of a
// machine that is enrolled and presents another key first.
func (m *subjectMatch) proofRefusal(subject string, cause error) error {
	//: The answer callers of the current key have always had.
	if !m.previous {
		//: Propagate it verbatim.
		return cause
	}
	//: refuse and not classify: wrapping would keep the identity's own code.
	return refuse(coreent.ErrNoPossession,
		errs.String("stage", "prove_previous_key"),
		errs.String("subject", subject),
		errs.String("detail", diagnose(cause)))
}

// identify finds the roster's entry for this subject and which of the machine's
// keys it publishes. It asks for no proof: what it answers is what the roster says
// of the key this machine names, not that the machine holds it.
func (s *Service) identify(roster *coreent.RosterValue, subject string, now time.Time) (match subjectMatch, err error) {
	want, lookupErr := roster.SubjectFor(subject)
	//: Absence from a verified roster reports as revoked; SubjectFor's own
	//: doc explains why that sentinel also covers "never approved".
	if lookupErr != nil {
		//: Propagate the refusal.
		return subjectMatch{}, lookupErr
	}
	//: A subject can outlive its own term even while the roster itself is
	//: fresh — the two dates bound different things. It serves through the grace
	//: the vendor signed after that term, and not past it.
	term := coreent.TermOf(want.ExpiresAt, want.GraceEndsAt)
	//: No term recorded is never one that has closed.
	if term.Over(now) {
		//: Refuse a subject whose individual term has closed.
		return subjectMatch{}, refuse(coreent.ErrLicenseExpired,
			errs.String("subject", subject),
			errs.String("expired_at", want.ExpiresAt.UTC().Format(time.RFC3339)))
	}

	got, printErr := s.identity.Fingerprint(subject)
	//: A subject listed upstream but with no local material cannot be matched.
	if printErr != nil {
		//: Propagate the absent-licence case.
		return subjectMatch{}, printErr
	}
	//: The published fingerprint is the identity; a local key that does not
	//: match it belongs to someone else. Byte equality, never a parse: the
	//: roster's spelling is the contract.
	if got == want.Fingerprint {
		//: The key this machine presents first is the published one.
		return subjectMatch{record: want, term: term, holder: s.identity}, nil
	}
	//: Someone else's, or this machine's own from before a rotation the roster
	//: has not caught up with.
	if previous, ok := s.previousIdentity(subject, want.Fingerprint); ok {
		//: The published key is the one being replaced.
		return subjectMatch{record: want, term: term, holder: previous, previous: true}, nil
	}
	//: Refuse an identity the roster does not recognise, in the terms of the
	//: key this machine presents.
	return subjectMatch{}, refuse(coreent.ErrKeyMismatch,
		errs.String("subject", subject),
		errs.String("condition", "the local fingerprint differs from the one the roster publishes"))
}

// previousIdentity returns the key this machine is replacing, when the identity
// offers one and the roster publishes exactly that one.
//
// A previous key that is missing, unreadable or not the published one is no
// answer rather than an error: the refusal then belongs to the current key.
func (s *Service) previousIdentity(subject, published string) (previous coreent.Identity, ok bool) {
	rotating, offers := s.identity.(coreent.PreviousOfferer)
	//: An identity that never rotates does not implement the sibling.
	if !offers {
		//: Nothing to try.
		return nil, false
	}
	previous, held := rotating.OfferPrevious(subject)
	//: A nil identity offered as one is read as none, never dereferenced.
	if !held || previous == nil {
		//: Nothing to try.
		return nil, false
	}
	got, printErr := previous.Fingerprint(subject)
	//: The same byte equality the current key is held to.
	if printErr != nil || got != published {
		//: Not the key the roster names.
		return nil, false
	}
	//: The published key, still to be proven.
	return previous, true
}

// provePossession demands a possession proof, bound to the authorised fingerprint when the
// identity can accept one.
//
// # What the two calls claim, and why they are different claims
//
// coreent.Identity's three methods cannot express "prove possession of the key
// the roster authorised". The engine asks Fingerprint what this machine
// presents, compares that answer itself, and then asks ProvePossession for a
// proof — so the authorised value never traverses the port and the
// implementation signs with whatever it finds on the SECOND call. Anything that
// replaced the material in between (a rotation, a remounted volume, a deliberate
// swap) is signed for, and the implementation had no way to notice: the strongest
// thing it can do unaided is remember the key object across the two calls and
// refuse a proof with nothing remembered, which detects a change without ever
// learning what the key was supposed to be.
//
// coreent.BoundProver carries the missing half, and is a SIBLING rather than a
// fourth parameter on ProvePossession because Identity is reachable through a
// pkg/v1 alias — ADR 0039, with ADR 0040 §4 removing the v0 licence from
// interfaces. See BoundProver's own comment for why widening would not even buy
// the guarantee that tempts it.
//
// # Why the fallback is not a weakening
//
// An identity that does not implement the sibling gets exactly the behaviour it
// had: the same call, the same refusal, the same window between the two. This
// function cannot close that window for an implementation that has not asked to
// have it closed, and a type assertion is how the absence is discovered — the
// same shape ADR 0052 uses for Deadliner and ADR 0049 for EntryFetcher.
func provePossession(holder coreent.Identity, subject, authorised string) error {
	//: Prefer the bound proof when the identity can make it: the roster's own
	//: value, in the roster's own spelling, so the implementation binds rather
	//: than infers.
	if bound, ok := holder.(coreent.BoundProver); ok {
		//: Possession of the key the roster authorised.
		return bound.ProvePossessionFor(subject, authorised)
	}
	//: Possession of whatever this machine holds, which is all the three-method
	//: port can ask for.
	return holder.ProvePossession(subject)
}

// regularFile reports whether path is a regular file, following symlinks.
//
// Following them is deliberate and applies to BOTH halves of a pair: a key
// symlinked in from a password manager or a mounted volume is an ordinary
// setup, and refusing it would break installs that work today. What must be
// refused is a path that could never have held a key — a directory, a socket,
// a FIFO — because those stat without error and would otherwise count as an
// identity.
func regularFile(path string) bool {
	info, statErr := os.Stat(path)
	//: An unreadable entry cannot be a usable half either way.
	return statErr == nil && info.Mode().IsRegular()
}

// closeBestEffort releases a reader without masking the caller's own error.
func closeBestEffort(c io.Closer, what string) {
	//: Best-effort Close: log and continue on failure.
	if cerr := c.Close(); cerr != nil {
		log.Printf("close %s: %v", what, cerr)
	}
}

// fetch retrieves one roster artefact, mapping every failure to
// coreent.ErrRosterUnreachable so callers can distinguish "cannot decide" from
// "decided no".
func (s *Service) fetch(url string) (body []byte, err error) {
	//: The client every roster origin is fetched through.
	return fetchWith(s.client, url)
}

// fetchWith is fetch over a given client, which the GitLab key set needs: its
// address must answer for itself.
func fetchWith(client Getter, url string) (body []byte, err error) {
	resp, getErr := client.Get(url)
	//: A transport failure means no decision is possible.
	if getErr != nil {
		//: Report the unreachable roster.
		//: classifyForeign: the Getter is the consumer's, and an errs-typed
		//: error of its own would win origin-wins and take this refusal out
		//: of the entitlement code range entirely.
		return nil, classifyForeign(coreent.ErrRosterUnreachable, getErr,
			errs.String("stage", "fetch"),
			errs.String("url", url))
	}
	//: Prevent a leaked connection on every path.
	defer closeBestEffort(resp.Body, url)

	//: Anything but 200 is an unusable answer, including a 404 from a
	//: repository that no longer publishes the roster.
	if resp.StatusCode != http.StatusOK {
		//: Report the unreachable roster.
		return nil, refuse(coreent.ErrRosterUnreachable,
			errs.String("stage", "fetch"),
			errs.String("url", url),
			errs.Int("status", resp.StatusCode))
	}

	//: The same bounded read the cache path uses, so "a bundle off the disk
	//: goes through the same door as a bundle off the wire" is true at the
	//: byte level and not merely at the signature check.
	return readBounded(resp.Body, url)
}

// readBounded reads at most maxArtefactBytes from r, refusing anything larger
// rather than buffering it.
//
// Shared by the network fetch and the cache read because BOTH sources are
// untrusted: an endpoint by construction, and a cache file because it sits on a
// disk its holder controls. An unbounded read hands either of them a
// memory-exhaustion lever, and having the rule in one place is what stops the
// two paths from drifting apart — which they already had, the cache reading
// with a plain os.ReadFile while the fetch was capped.
//
// what names the source in the diagnostics: a URL, or a path.
func readBounded(r io.Reader, what string) (body []byte, err error) {
	//: Read one byte past the cap so "at the cap" and "over the cap" are
	//: distinguishable without a second syscall.
	data, readErr := io.ReadAll(io.LimitReader(r, maxArtefactBytes+1))
	//: A truncated read cannot be authenticated.
	if readErr != nil {
		//: Report the unusable artefact.
		//: classifyForeign for the same reason as the GET: this reader is a
		//: response Body the consumer's Getter handed back.
		return nil, classifyForeign(coreent.ErrRosterUnreachable, readErr,
			errs.String("stage", "read"),
			errs.String("source", what))
	}
	//: An artefact past the cap is either corrupt or hostile; either way it
	//: is not a roster we should try to authenticate.
	if int64(len(data)) > maxArtefactBytes {
		//: Report the unusable artefact.
		return nil, refuse(coreent.ErrRosterUnreachable,
			errs.String("stage", "read"),
			errs.String("source", what),
			errs.String("condition", "artefact at or past the cap"),
			errs.Int64("limit_bytes", maxArtefactBytes),
			errs.Int("got_bytes", len(data)))
	}
	//: Return the raw artefact for signature verification.
	return data, nil
}
