package entitlement

import (
	"strings"
	"time"

	"github.com/kitsunium/sdk/internal/kernel/errs"
)

// RosterLifetime bounds how long a verified grant survives without a fresh
// fetch. It is the single dial of the whole scheme: it caps both how long a
// revoked subject keeps working and how long a hostile endpoint can replay a
// genuine roster.
const RosterLifetime time.Duration = 24 * time.Hour

// ciEntitlementStage names the CI-seat lookup in the stage field of every
// refusal it raises. A constant rather than four literals: the four refusals
// are one operation, and a typo in one of them would split it in a log query.
const ciEntitlementStage string = "ci_entitlement"

// subjectLookupStage names the device-subject lookup in the stage field of the
// refusal it raises.
const subjectLookupStage string = "subject_lookup"

// RosterValue is the signed statement of who may run the linter. It carries
// no secret: every field is publishable, which is why it can live in a public
// repository. Authority comes from the detached signature, never from the
// origin that served the bytes.
type RosterValue struct {
	// IssuedAt is when the vendor signed this roster.
	IssuedAt time.Time `json:"iat"`
	// ExpiresAt closes the roster's own signing-freshness window. Past it
	// the roster is refused even though its signature still verifies. This
	// bounds replay and revocation latency for the roster as a whole; it is
	// independent of any one subject's ExpiresAt below.
	ExpiresAt time.Time `json:"exp"`
	// Subjects maps a client UUID to what the roster records for it.
	Subjects map[string]SubjectValue `json:"subjects"`
	// RequiredVersion is the lowest binary version allowed to run, as a
	// SemVer tag ("v1.5.14"). Empty means no floor, which is how a roster
	// published before this field existed behaves — absence must not lock
	// out every client that predates it.
	//
	// It lives HERE, in the signed roster, rather than being read from a
	// release API, and that placement is the whole design. The roster is
	// already fetched on every cold start and already authenticated against
	// the compiled-in anchor, so a mandatory update inherits both properties
	// for free: it cannot be skipped by staying offline (the fetch is
	// mandatory), and it cannot be forged by redirecting the endpoint (the
	// signature is checked first). A version read from an unauthenticated
	// API would be defeated by one line in /etc/hosts.
	RequiredVersion string `json:"minv,omitempty"`
	// Floors records the recent raises of RequiredVersion, so that a refusal can say
	// since when a build is below it. It refuses nobody: RequiredVersion alone does.
	//
	// The publisher may drop old raises, as long as it keeps the newest one that is
	// older than the longest delay any reader gives. Absent, no date is known.
	Floors []FloorValue `json:"minvs,omitempty"`
	// CIAccounts maps a CI account's key to what the roster grants its runs. A
	// run proven to be that account's may be authorised without spending one of
	// the licence's device seats.
	//
	// The key is "github:<id>" or "gitlab:<host>:<id>", as CIAccountValue.Key
	// spells it: one number under two forges is two accounts. A key with no
	// prefix is GitHub's, which is how every roster published before the prefix
	// existed reads. When both spellings of one GitHub account are present, the
	// earliest recorded term wins. Revoking an account by removing it means
	// removing both: the spelling left behind still grants the seat.
	//
	// Keyed by id and never by login: a login can be renamed, and a released
	// one can be claimed by somebody else, so matching on the name would turn
	// a freed handle into a way in.
	//
	// Absent for a roster that grants no CI entitlement, which is also how
	// every roster published before this field existed behaves — absence must
	// not be read as anything but "no CI seat".
	CIAccounts map[string]CIEntitlementValue `json:"ci,omitempty"`
	// CIRelaxed restores the historical fall-through: inside a CI run a
	// failed CI seat stops being a refusal and the device path answers next.
	//
	// The DEFAULT is the strict direction, which is the inversion this field
	// records. A CI seat used to be tried first and every failure swallowed,
	// so a device key dropped onto a runner bought unlimited CI without any CI
	// entitlement — the one hole a licence scheme aimed at CI cannot leave
	// open. Requiring the seat is now what happens unless this says otherwise.
	//
	// It lives in the signed roster, and that placement is the whole design.
	// "A CI run need not prove it is one" is a statement only the
	// vendor is entitled to make, and it has to travel somewhere the party
	// being checked cannot rewrite — a flag or an environment variable would
	// be set by that very party. Note the direction: this field can only
	// RELAX, so forging it is the one thing an attacker would want and the one
	// thing the signature prevents; absence, which is what any tampering
	// produces, is the strict reading.
	//
	// The strictness applies only where a seat could be proven: both GitHub
	// Actions runner variables are present, or the GitLab token variable the
	// product names. A laptop never had a seat to prove, and refusing one would be a
	// far worse defect than the hole this closes.
	CIRelaxed bool `json:"cilax,omitempty"`
	// GitLabIssuers lists the GitLab instances whose job tokens may prove a CI
	// run, each as the exact `iss` its tokens carry: "https://gitlab.com".
	//
	// Anyone can run a GitLab instance and mint tokens naming any namespace, so
	// which instances count is the vendor's to say, in the document it signs. A
	// token's issuer is compared byte for byte, and the keys are fetched from the
	// listed entry. An entry GitLabHost does not accept is never used.
	//
	// Listing an instance trusts the whole of it, since a forge's administrators
	// issue its tokens. A roster anyone can read also publishes the host of each
	// instance it lists.
	//
	// Absent or empty accepts no GitLab token, which is how every roster
	// published before this field existed behaves.
	GitLabIssuers []string `json:"gitlab_issuers,omitempty"`
}

// FloorValue is one raise of the version floor. A roster keeps several, because each
// build is late since the first one above it and not since the last.
type FloorValue struct {
	// Version is the minimum it set, spelled as RequiredVersion.
	Version string `json:"v"`
	// At is when it became the minimum. The zero value means the vendor gave no date,
	// or one that could not be read, so a caller has none to count a delay from.
	At time.Time `json:"at,omitzero"`
}

// CIEntitlementValue is what the roster grants one account's CI: a seat without a device,
// which ends as a subject's license does.
type CIEntitlementValue struct {
	// ExpiresAt closes the entitlement, and is the licence's own term so CI
	// stops exactly when the devices do. The zero value means no term was
	// recorded, treated as no expiry rather than an instantly-closed one —
	// the same rule SubjectValue follows, for the same reason.
	ExpiresAt time.Time `json:"exp"`
	// GraceEndsAt is until when the seat still serves once ExpiresAt has passed, as for a
	// subject, so that CI and the devices of one licence stop together.
	GraceEndsAt time.Time `json:"grace,omitzero"`
}

// CIEntitlementFor returns what the roster grants an account's CI runs.
//
// accountID is the key CIAccountValue.Key spells; a bare id is GitHub's. An
// account of one forge never matches an entry of another.
//
// Absence is not an error worth distinguishing from a refusal here: either
// way the caller falls back to the device path, which is what an
// unentitled CI run should do.
//
// All four refusals render the SAME sentence, which is deliberate: a refusal
// naming the account it refused hands the party being kept out a way to read
// the roster one probe at a time. Which account, and which deadline, travel as
// FIELDS — errs.FieldsOf reaches them, err.Error() does not — and the condition
// field is what keeps "no roster at all" distinguishable from "this account has
// no seat" for the operator who is entitled to the difference.
func (r *RosterValue) CIEntitlementFor(accountID string, now time.Time) (entitlement CIEntitlementValue, err error) {
	//: A nil roster would panic on the lookup below. Refusing instead is the
	//: only acceptable answer: this path must never do worse than fall back
	//: to the device check, and taking the process down over a CI seat is
	//: very much worse.
	if r == nil {
		//: Report the refusal.
		return CIEntitlementValue{}, errs.Wrap(ErrCINotEntitled, errs.WrapParams{},
			errs.String("stage", ciEntitlementStage),
			errs.String("condition", "no roster to check against"))
	}
	//: An empty id cannot match anything, and treating it as a lookup would
	//: let a token with no owner claim whatever an empty key happened to hold.
	if accountID == "" {
		//: Refuse rather than look up nothing.
		return CIEntitlementValue{}, errs.Wrap(ErrCINotEntitled, errs.WrapParams{},
			errs.String("stage", ciEntitlementStage),
			errs.String("condition", "no account id to match"))
	}
	recorded, listed := r.ciEntry(accountID)
	//: An account the roster does not list gets no free seat. That covers a
	//: licence whose last device was revoked, one that never recorded an id,
	//: and an account with no licence at all.
	if !listed {
		//: Report the refusal, with the account in a field rather than in the
		//: sentence.
		return CIEntitlementValue{}, errs.Wrap(ErrCINotEntitled, errs.WrapParams{},
			errs.String("stage", ciEntitlementStage),
			errs.String("condition", "no entry for this account id"),
			errs.String("account_id", accountID))
	}
	//: A term that has closed, its grace included, stops CI as surely as it stops
	//: a device.
	if TermOf(recorded.ExpiresAt, recorded.GraceEndsAt).Over(now) {
		//: Report the expired entitlement. The deadline is a field for the
		//: same reason the account is: it is a fact about the licence, and a
		//: refusal is not where an unentitled caller learns facts about it.
		return CIEntitlementValue{}, errs.Wrap(ErrCINotEntitled, errs.WrapParams{},
			errs.String("stage", ciEntitlementStage),
			errs.String("condition", "the account's CI seat has expired"),
			errs.String("account_id", accountID),
			errs.String("expired_at", recorded.ExpiresAt.UTC().Format(time.RFC3339)))
	}
	//: Entitled, for as long as the licence is.
	return recorded, nil
}

// ciEntry looks an account key up, reading a bare id as GitHub's.
func (r *RosterValue) ciEntry(accountID string) (entry CIEntitlementValue, listed bool) {
	//: A GitLab account has one spelling, so it matches its own key or nothing.
	if strings.HasPrefix(accountID, gitlabKeyPrefix) {
		entry, listed = r.CIAccounts[accountID]
		//: Never the bare number: that one is GitHub's.
		return entry, listed
	}
	id := strings.TrimPrefix(accountID, githubKeyPrefix)
	//: A separator left over is an unknown forge, or a GitHub id spelling
	//: another forge's key.
	if id == "" || strings.Contains(id, ciKeySeparator) {
		//: No such account.
		return CIEntitlementValue{}, false
	}
	prefixed, hasPrefixed := r.CIAccounts[githubKeyPrefix+id]
	legacy, hasLegacy := r.CIAccounts[id]
	//: The ordinary case: one spelling, or none.
	if !hasPrefixed || !hasLegacy {
		//: The absent one is the zero value, so only the listed one answers.
		if hasLegacy {
			//: Published before the prefix existed.
			return legacy, true
		}
		//: The prefixed entry, or nothing.
		return prefixed, hasPrefixed
	}
	legacyEnd := TermOf(legacy.ExpiresAt, legacy.GraceEndsAt).EndsAt()
	prefixedEnd := TermOf(prefixed.ExpiresAt, prefixed.GraceEndsAt).EndsAt()
	//: Both: the tightest term, grace included, and a zero one is "none recorded"
	//: rather than the earliest.
	if prefixedEnd.IsZero() || (!legacyEnd.IsZero() && legacyEnd.Before(prefixedEnd)) {
		//: The legacy entry ends first, or is the only one with a term.
		return legacy, true
	}
	//: The prefixed entry ends first.
	return prefixed, true
}

// SubjectValue is one enrolled client's entry: the fingerprint that proves
// which key is theirs, and the date past which their own entitlement closes
// regardless of how fresh the roster itself is.
type SubjectValue struct {
	// Fingerprint is the SHA256 fingerprint of the subject's public key.
	// Recording the fingerprint rather than the key itself keeps the roster
	// small and makes the comparison exact.
	Fingerprint string `json:"fp"`
	// ExpiresAt closes this subject's individual term. The zero value means
	// no term was recorded, which is treated as no expiry rather than an
	// instantly-closed one — a subject published before this field existed
	// must not be locked out by its mere absence.
	ExpiresAt time.Time `json:"exp"`
	// GraceEndsAt is until when this subject still serves once ExpiresAt has passed. The
	// zero value, and a date that is not after ExpiresAt, is no grace, which is how a
	// subject published before this field existed behaves. A subject without a term has
	// none either.
	//
	// A reader that predates the field ignores it and refuses at ExpiresAt, which is the
	// stricter answer. It delays an expiry and nothing else: a subject taken out of the
	// roster is refused, in its grace as before it.
	GraceEndsAt time.Time `json:"grace,omitzero"`
}

// SubjectFor returns the roster's record for a subject. A missing entry
// reports ErrRevoked, but the roster is a stateless snapshot with no
// history: absence is exactly how a withdrawn licence looks, and it is
// indistinguishable here from a subject whose enrolment was never approved
// in the first place. Callers surfacing this to a human must name both
// possibilities rather than assert the more alarming one as fact.
//
// The refused subject travels as a FIELD and not in the sentence. A revocation
// that quotes back the uuid it refused confirms that uuid to whoever presented
// it, which is a thing a refusal has no business doing; errs.FieldsOf still
// hands it to the operator's log.
//
// It is total on a nil receiver, which its sibling CIEntitlementFor has always
// been. Reachable through the Roster alias in framework/entitlement, where a
// consumer holding a nil roster got a panic from one method and a refusal from
// the other.
func (r *RosterValue) SubjectFor(uuid string) (subject SubjectValue, err error) {
	//: A nil roster dereferences on the lookup below. CIEntitlementFor has
	//: refused this since it was written; this one panicked, and the two
	//: answers to the same input were never a decision anyone took. The
	//: device path is the MORE important of the two to keep total: a licence
	//: check that takes the process down has failed in the one way worse than
	//: refusing, and the refusal is what a caller already handles.
	if r == nil {
		//: Same sentinel the absent-subject case reports, for the same
		//: reason — a roster that does not vouch for this subject, whether
		//: because it omits them or because there is no roster at all, is a
		//: refusal and never a grant. ErrRosterUnreachable would have been
		//: the wrong answer: it means "cannot decide, retry", and a caller
		//: obeying it would retry a nil pointer forever.
		return SubjectValue{}, errs.Wrap(ErrRevoked, errs.WrapParams{},
			errs.String("stage", subjectLookupStage),
			errs.String("condition", "no roster to check against"),
			errs.String("subject", uuid))
	}
	sv, listed := r.Subjects[uuid]
	//: Absent from a roster that itself verified is not broken, but it is
	//: not unambiguously "revoked" either — see the doc comment above.
	if !listed || sv.Fingerprint == "" {
		//: A subject the roster lists with no fingerprint is a broken
		//: publisher rather than a withdrawal, and the two are one sentinel
		//: on purpose. Only the field says which happened.
		condition := "no entry for this uuid"
		//: Listed means the entry exists and its fingerprint is empty.
		if listed {
			//: Name the publisher defect rather than the withdrawal.
			condition = "the entry carries no fingerprint"
		}
		//: Report the sentinel so the caller can exit with the right code;
		//: the ambiguity is the caller's to explain, not this package's.
		return SubjectValue{}, errs.Wrap(ErrRevoked, errs.WrapParams{},
			errs.String("stage", subjectLookupStage),
			errs.String("condition", condition),
			errs.String("subject", uuid))
	}
	//: Return the recorded entry for comparison against the local key.
	return sv, nil
}
