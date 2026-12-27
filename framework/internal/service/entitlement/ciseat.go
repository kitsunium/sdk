package entitlement

import (
	"crypto/rsa"
	"time"

	"github.com/kitsunium/sdk/internal/kernel/errs"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
)

// ciProvider names which forge could prove this run.
type ciProvider uint8

const (
	// ciNone is a process no forge offers a token to.
	ciNone ciProvider = iota
	// ciGitHub is a GitHub Actions run granted `id-token: write`.
	ciGitHub
	// ciGitLab is a GitLab job that declares the token the product names.
	ciGitLab
)

// ciProof is what a verified CI token established, whichever forge signed it.
type ciProof struct {
	// account is the roster's entitlement key.
	account coreent.CIAccountValue
	// subject names the run in the grant, after "ci:".
	subject string
	// expiresAt is the token's own expiry, which the grant may not outlive.
	expiresAt time.Time
}

// provider reports which forge this process could be proven by. Like InCI it is
// no proof: anyone can set a variable.
func (s *Service) provider() ciProvider {
	//: GitHub Actions first, so adding GitLab changes nothing there.
	if InCI() {
		//: Both runner variables are present.
		return ciGitHub
	}
	//: The variable the product names, when it names one.
	if s.gitLabToken() != "" {
		//: A GitLab job that declares its token.
		return ciGitLab
	}
	//: A laptop, or a job that declares nothing.
	return ciNone
}

// ciSeat authorises a proven CI run, or explains why it cannot.
//
// Every failure is silent to the caller by design: not being in CI, not having
// a token, not being covered are all ordinary, and the device path is what
// answers next. Only a device failure is ever reported to a human, because
// only a device failure is something they can act on.
func (s *Service) ciSeat(roster *coreent.RosterValue, now time.Time) (grant coreent.GrantValue, err error) {
	provider := s.provider()
	//: Nothing to try outside CI, and no reason to fetch a key set.
	if provider == ciNone {
		//: Report it as unprovable; the caller falls through.
		return coreent.GrantValue{}, refuse(coreent.ErrCIUnverifiable,
			errs.String("stage", "ci_seat"),
			errs.String("condition", "no forge offered this process a token"))
	}
	//: A roster with no CI block entitles nobody, so the round trips below
	//: would be spent to reach a refusal that is already known.
	if len(roster.CIAccounts) == 0 {
		//: Report the refusal without touching the network.
		return coreent.GrantValue{}, refuse(coreent.ErrCINotEntitled,
			errs.String("stage", "ci_seat"),
			errs.String("condition", "the roster carries no CI block at all"))
	}

	prove := s.githubProof
	//: The two forges differ in how a run is proven and in nothing after it.
	if provider == ciGitLab {
		prove = s.gitLabProof
	}
	proof, proofErr := prove(roster, now)
	//: Propagate whatever refused: an unverifiable token, or an account the
	//: roster does not cover.
	if proofErr != nil {
		//: Report the refusal.
		return coreent.GrantValue{}, proofErr
	}

	entitlement, entitlementErr := roster.CIEntitlementFor(proof.account.Key(), now)
	//: Authentic is not entitled: the roster decides which accounts are.
	if entitlementErr != nil {
		//: Propagate the refusal.
		return coreent.GrantValue{}, entitlementErr
	}
	//: The subject names the run rather than a device, so `license status`
	//: and any log say which repository was authorised.
	//:
	//: THREE bounds and not two. The roster's window and the account's term are
	//: the two a device grant rests on; a CI seat rests on a third document, the
	//: CI token, and core/grant.go's invariant is that "a grant may not
	//: outlive the document that authorised it". It did: the token is minted for
	//: at most its forge's ceiling and the seat outlived it by up to a day, so an
	//: exfiltrated token bought a grant lasting far longer than the token. The
	//: claim is taken as written, with no clockSkew added — checkTiming allows
	//: skew to ADMIT a token, which is permissive and correct there, while the
	//: same allowance on a BOUND would extend the grant past the proof.
	//: A grant that is expired the instant it is returned is not an answer.
	//:
	//: checkTiming admits a token until exp + clockSkew, which is permissive
	//: and correct THERE: a local clock two minutes fast must not reject a
	//: token GitHub still considers live. But the bound above is the raw exp,
	//: so inside that allowance Verify succeeded and the grant it returned was
	//: already past its deadline — a successful verification handing back
	//: authorization every consumer must immediately reject.
	//:
	//: Refused rather than extended. Widening the deadline to exp + clockSkew
	//: would put the grant past the document that authorised it, which is the
	//: invariant the third bound was added for in the first place; and a CI
	//: seat built on a token that has actually expired buys a run nothing it
	//: could use. The skew allowance keeps doing its job for a token whose exp
	//: is still ahead, which is every ordinary run.
	//: `!After` and not `After`: the boundary belongs to the refusal. At
	//: now == exp the grant's NotAfter is now, and Expired compares strictly,
	//: so it reports that grant UNEXPIRED — a grant with zero usable lifetime
	//: that every consumer would then try to use. My own row for this read
	//: "expired at this very instant" and planted -1s, which is not the
	//: instant; the tokenWindow: 0 row below is.
	if !proof.expiresAt.After(now) {
		//: Named as the token's problem, not the roster's or the account's.
		return coreent.GrantValue{}, refuse(coreent.ErrCIUnverifiable,
			errs.String("stage", "ci_seat"),
			errs.String("condition", "the CI token expired before this verification, so any grant built on it would be expired the instant it was returned"),
			errs.String("token_exp", proof.expiresAt.UTC().Format(time.RFC3339)),
			errs.String("now", now.UTC().Format(time.RFC3339)))
	}

	term := coreent.TermOf(entitlement.ExpiresAt, entitlement.GraceEndsAt)
	//: Entitled as CI, for as long as all three documents hold.
	return coreent.GrantValue{
		Subject:     "ci:" + proof.subject,
		VerifiedAt:  now,
		NotAfter:    coreent.GrantDeadline(now, roster.ExpiresAt, term.EndsAt(), proof.expiresAt),
		CI:          proof.account,
		State:       term.State(now, s.expiryNotice),
		ExpiresAt:   term.ExpiresAt,
		GraceEndsAt: term.GraceEndsAt,
	}, nil
}

// githubProof mints and verifies this run's GitHub Actions token.
func (s *Service) githubProof(roster *coreent.RosterValue, now time.Time) (proof ciProof, err error) {
	keys, keysErr := s.publishedJWKS()
	//: A key set we cannot obtain leaves the token unverifiable. Refusing is
	//: the only safe direction: granting a seat because the check could not
	//: run would make blocking one endpoint an entitlement.
	if keysErr != nil {
		//: Propagate the unverifiable case.
		return ciProof{}, keysErr
	}

	claims, verifyErr := VerifyCI(s.bearerFetch, keys, roster, s.product.audience(), now)
	//: Propagate whatever refused: unverifiable token, or an account the
	//: roster does not cover.
	if verifyErr != nil {
		//: Report the refusal.
		return ciProof{}, verifyErr
	}
	//: The repository names the run; the owner's id is what is entitled.
	return ciProof{
		account:   githubAccount(claims),
		subject:   claims.Repository,
		expiresAt: time.Unix(claims.ExpiresAt, 0),
	}, nil
}

// publishedJWKS fetches GitHub's signing keys.
//
// # Fetched every time, cached never, retried never
//
// There is no key-set cache anywhere in this package, and that is the design
// rather than an omission — it is what makes a GitHub key rotation a non-event:
// every verification reads the currently published set, so the next verification
// after a rotation sees the new key with no cache to invalidate and no process
// to restart. The cost is one round trip per CI verification, which is already
// being paid for the roster.
//
// What there is also no mechanism for is a SECOND fetch when the token names a
// kid the set does not publish, and selectKey's own comment used to claim its
// caller performed one. It never did, and building one would be worse than the
// gap it appears to close:
//
//   - it cannot help. A second GET of the same URL, seconds after the first,
//     from the same process and the same network path, returns the same bytes.
//     An endpoint that does not publish a kid does not publish it twice.
//   - it would be an amplification lever. The fetch happens BEFORE any token is
//     examined and exactly once per verification, so no token can currently
//     cause a request. A refresh keyed on an unknown kid reverses that: a
//     random kid per invocation would buy a request per invocation, aimed at
//     somebody else's host, and would then need rate limiting to be safe —
//     new state, a timer, and a bound, to restore a property the absence of the
//     feature already has.
//   - the cache it presupposes does not exist. "Refresh on unknown kid" is the
//     repair for a STALE cached set. Adding the cache to make the refresh
//     meaningful would introduce the staleness the refresh then fixes.
//
// So an unknown kid refuses, and Test_Service_ciSeat_fetchesTheKeySetOncePerVerification
// and Test_Service_ciSeat_picksUpARotationOnTheNextVerification are what keep
// these two paragraphs answerable to the code.
//
// Bounded by the same reader the roster fetch uses: the endpoint is untrusted
// by construction, and an unbounded read hands it a memory-exhaustion lever.
//
// It reuses that reader and therefore inherits its VOCABULARY, which is the
// subtle part: s.fetch speaks in coreent.ErrRosterUnreachable because its other caller
// is fetching a roster. A JWKS outage is not a roster outage, and letting that
// sentinel out of here mislabels it — the endpoint that went down is GitHub's
// key set, not the licence roster. Worse, it is not only a wording problem:
// licenseExitCode and licenseAdvice both match coreent.ErrRosterUnreachable ahead of
// the CI sentinels, so a strict CI refusal during a GitHub outage exited
// "cannot reach the licence roster" and sent its operator to check a network
// path that was working. The cause is kept as a FIELD and the chain stops here.
func (s *Service) publishedJWKS() (keys map[string]*rsa.PublicKey, err error) {
	//: One fixed address, through the roster's client.
	return s.publishedKeys(s.client, ActionsJWKSURL)
}

// publishedKeys fetches a forge's key set from url, reporting an outage as a CI
// failure and never as a roster one — publishedJWKS says why.
func (s *Service) publishedKeys(client Getter, url string) (keys map[string]*rsa.PublicKey, err error) {
	raw, fetchErr := fetchWith(client, url)
	//: Unreachable keys mean the token cannot be checked at all.
	if fetchErr != nil {
		//: Report it as unverifiable rather than as a refusal, and as a CI
		//: failure ONLY. refuse and not classify: classify would hand the
		//: fetch error to errs.Wrap, whose origin-wins rule would then make
		//: coreent.ErrRosterUnreachable the identity of what leaves here.
		//:
		//: particulars and not Error(): the fetch error's sentence is now the
		//: wire-safe one and names neither the url nor what the transport
		//: said, while its PRIVATE half is the roster vocabulary this whole
		//: function exists to keep out. The fields and the foreign cause are
		//: the only part that is both useful here and free of it.
		return nil, refuse(coreent.ErrCIUnverifiable,
			errs.String("stage", "fetch_jwks"),
			errs.String("cause", particulars(fetchErr)))
	}
	//: Parse refuses a set with no usable key rather than returning an empty
	//: map, which would report every token as an unknown kid.
	return ParseJWKS(raw)
}

// ciRefusalIsFinal reports whether a ciSeat failure must be REPORTED rather
// than fallen through.
//
// Inside a CI run it is final by DEFAULT, which is the inversion this
// function carries. Falling through used to be unconditional: a runner that
// also held a device key could use it, so a single copied key bought unlimited
// CI without any CI entitlement. For a scheme whose whole point is to meter CI,
// that is the hole, and it was open by construction rather than by oversight.
//
// Two conditions still gate it, both load-bearing. inCI, because a laptop never
// had a seat to prove and refusing one would be a far worse defect than the
// hole being closed. And the roster's CIRelaxed, because a self-hosted runner
// legitimately carrying a device key is a real deployment the vendor may want
// to keep working — stated once, in the one document nobody else can write.
//
// The direction matters. This field can only RELAX, so absence — which is what
// any tampering, truncation or substitution produces — reads as strict. There
// is no way to forge a downgrade; the signature is what makes that true.
//
// A vendor that publishes no `ci` block at all now refuses every CI run, and
// that is deliberately NOT special-cased: it is a coherent statement rather
// than a malformed value, it fails loudly with an error naming the account, and
// one re-signature undoes it. It is also the deployment step that has to happen
// before the next release ships.
func ciRefusalIsFinal(roster *coreent.RosterValue, inCI bool) bool {
	//: A nil roster cannot have relaxed anything, and this path must never do
	//: worse than fall back to the device check — taking the process down over
	//: a CI seat is very much worse.
	if roster == nil {
		//: Fall through, as every caller before this existed did.
		return false
	}
	//: Strict wherever a seat was provable, unless the vendor said otherwise.
	return inCI && !roster.CIRelaxed
}

// ciContext annotates a device refusal with the CI failure that preceded it.
//
// Every ciSeat failure is swallowed so the device path can answer, which is
// right up to the moment the device path ALSO refuses: the reason the seat did
// not work out — the roster covers no CI account, the token was minted for
// another owner, the key set was unreachable — is the actionable half on a
// runner, and it was the half being dropped entirely.
//
// The CI cause is folded in as TEXT — two fields, `ci_refusal` for the seat's
// own sentence and `ci_detail` for the particulars behind it — and never as
// a wrapped error, and that is the whole safety of this function. Wrapping it
// would splice the seat's error CHAIN into the device refusal, and that chain
// is not limited to CI sentinels: publishedJWKS goes through the same bounded
// fetch the roster does, so a JWKS outage carries coreent.ErrRosterUnreachable
// inside coreent.ErrCIUnverifiable. licenseExitCode matches
// coreent.ErrRosterUnreachable BEFORE coreent.ErrLicenseExpired, and
// licenseAdvice does the same — so an expired licence on a runner during a
// GitHub outage would have been reported as "cannot reach the licence roster"
// and exited with the wrong code. Taking the text and dropping the chain is
// exactly the split wanted: the device sentinel stays the only one any dispatch
// can see.
//
// annotate rather than a bare errs.Wrap, because the device refusal may not be
// ours at all: coreent.Identity is a port, and Discover is free to return a
// plain error. Zero WrapParams over one of those returns
// CodeInvalidWrapParams, which would replace the consumer's own refusal with
// "internal wrap failure" on the one path that reports it. annotate returns
// such an error untouched and drops the annotation instead.
//
// Where the text actually lands, stated plainly because it is less than it
// looks: a caller printing a FIXED advice string per sentinel never sees this
// field. It reaches a structured debug log, errs.FieldsOf, and any fallback for
// refusals that have no table entry. Making an advice table CI-aware is a
// change to that table, not to this function.
//
// Outside CI there is nothing to add: the seat was never attempted, and "not
// running in CI" is noise on a laptop.
func ciContext(deviceErr, ciErr error, inCI bool) error {
	//: Nothing to annotate, or nobody to annotate it for.
	if ciErr == nil || !inCI {
		//: Report the device refusal unchanged.
		return deviceErr
	}
	seat := []errs.FieldValue{errs.String("ci_refusal", ciErr.Error())}
	//: The seat's sentence is now the wire-safe one, so it names the sentinel
	//: and not which of the three ways that sentinel was reached. Those live
	//: in the seat error's OWN fields, and carrying them is the difference
	//: between "the CI seat was refused" and "the roster carries no CI block
	//: at all" — which is the whole reason this annotation exists.
	if detail := particulars(ciErr); detail != "" {
		seat = append(seat, errs.String("ci_detail", detail))
	}
	//: Origin wins on the device refusal, so its sentinel stays reachable
	//: through errors.Is; the seat's chain deliberately does not come with it.
	return annotate(deviceErr, seat...)
}
