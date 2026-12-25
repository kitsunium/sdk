package entitlement

import (
	"fmt"
	"strings"
	"time"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
	"github.com/kitsunium/sdk/pkg/v1/data/semver"
)

// RequiresUpdate reports whether `current` is below the roster's floor.
//
// The comparison is SemVer, not string ordering: "v1.5.9" sorts after
// "v1.5.14" lexically, which would let exactly the builds a floor is meant
// to retire keep running.
//
// Two cases deliberately do NOT require an update:
//
//   - No floor recorded. A roster published before this field existed must
//     not lock out every client that predates it.
//   - A binary NEWER than the floor. A release candidate under test, or a
//     mirror that was rolled back, must keep working — the updater only ever
//     moves forward, so refusing a newer build would leave it with no way
//     out at all.
//
// "Cannot be ordered" is NOT one case but two, and they fail in OPPOSITE
// directions. Treating them alike is what made the floor optional:
//
//   - An unparseable FLOOR fails OPEN. A typo in the roster is the vendor's
//     mistake, and bricking every client in the field over it would be far
//     worse than a missed upgrade prompt. The licence check itself is
//     unaffected.
//   - An unparseable, absent or unstamped CURRENT fails CLOSED. "dev" used to
//     pass here on the grounds that a source build "carries no anchor either"
//     — true of the ordinary developer loop, and irrelevant to the case that
//     matters: a build that DOES carry an anchor and reports "dev" satisfied
//     the licence check while ignoring the floor entirely. The same held for
//     a caller that simply never called WithVersion, which is one forgotten
//     method call away and was already true of `license status`.
//
// The asymmetry is the point. A binary cannot demonstrate it is at or above
// a bar it cannot name, and the action that resolves it — install a published
// build — is precisely what coreent.ErrUpdateRequired already asks for. The cost is
// stated where it is paid: an anchored build whose version stamp failed is
// refused, and the ordinary unanchored developer loop never reaches this
// function at all because enforceLicense returns before Verify is called.
func RequiresUpdate(current, floor string) bool {
	floorTag := normaliseTag(floor)
	//: Nothing to enforce, and nothing that CAN be enforced, reach the same
	//: answer through the same predicate: an absent floor is not valid semver
	//: either. Absence is how every roster published before the field existed
	//: behaves; a mistyped one is the vendor's error. Both fail open.
	if !semver.IsValid(floorTag) {
		//: Nothing to compare against.
		return false
	}

	currentTag := normaliseTag(current)
	//: A binary that cannot name its own version cannot show it clears the
	//: bar. "dev" needs no case of its own — it is simply not a version, so
	//: it lands here with the empty string and every other unorderable stamp,
	//: and all of them are below a floor that IS well formed.
	if !semver.IsValid(currentTag) {
		//: Unidentifiable is below the floor.
		return true
	}

	//: Strictly below the floor is the only remaining case that requires an
	//: update: equal passes, and newer passes so a candidate build or a
	//: rolled-back mirror is not left stranded.
	return semver.Compare(currentTag, floorTag) < 0
}

// normaliseTag puts a version into the "vX.Y.Z" form pkg/v1/data/semver requires,
// tolerating the bare "1.5.14" that a build stamp produces.
func normaliseTag(version string) string {
	trimmed := strings.TrimSpace(version)
	//: semver.IsValid rejects a tag without its leading "v"; the build
	//: stamp writes one without, so accept both spellings.
	if trimmed != "" && !strings.HasPrefix(trimmed, "v") {
		//: Add the prefix the package expects.
		return "v" + trimmed
	}
	//: Already in the expected form.
	return trimmed
}

// UpdateRequiredError is the refusal raised when a binary sits below the
// roster's floor. It carries both versions as FIELDS, not just in its
// message, because the caller has to act on the floor and not merely print
// it: after upgrading it must check that the newly installed build actually
// clears the bar.
//
// Without that, a floor the published release cannot satisfy — a roster
// asking for v9.9.9 while the mirror still serves v1.5.10 — makes the gate
// upgrade to no effect, re-execute, refuse again, and loop forever. That is
// not hypothetical: it is what the end-to-end test did before this type
// existed.
type UpdateRequiredError struct {
	// Current is the version of the binary that was refused.
	Current string
	// Required is the lowest version the roster accepts.
	Required string
	// Grant is what Verify would have returned had the version cleared the
	// floor, or nil when the machine is not entitled either. It authorises
	// nothing: the refusal stands, and it only tells a machine the vendor would
	// serve once updated from one it would not.
	Grant *coreent.GrantValue
	// GrantErr is why Grant is nil, and nil when Grant is set. It is a field and
	// not part of the Unwrap chain, so errors.Is answers ErrUpdateRequired on
	// this refusal and never, say, ErrRevoked. Both fields are nil on a refusal
	// UpdateRefusal built, since no roster was read for it.
	GrantErr error
	// Since is when the roster first asked for more than Current: the earliest date
	// among the recorded raises above it. The zero value means unknown: no raise above
	// it is recorded, or one of them has no date.
	//
	// It lifts nothing. A caller that leaves its users some days counts them from here,
	// and judges a date in the future, which is reported as it was signed.
	Since time.Time
}

// Error renders both versions: "from what, to what" is the only question
// anyone asks at that point.
func (e *UpdateRequiredError) Error() string {
	//: Name both ends so the message is actionable on its own.
	return fmt.Sprintf("this build is %s, the published minimum is %s", e.Current, e.Required)
}

// Unwrap ties the typed error to the sentinel so errors.Is keeps working
// through the exit-code dispatch.
func (e *UpdateRequiredError) Unwrap() error {
	//: The sentinel is what every errors.Is call in the gate matches on.
	return coreent.ErrUpdateRequired
}

// UpdateRefusal builds the error a caller reports when the floor is not met.
func UpdateRefusal(current, floor string) error {
	//: A typed error so the caller can read the floor back, not just show it.
	return &UpdateRequiredError{Current: current, Required: floor}
}

// floorRefusal builds the refusal Verify returns, carrying what authorise
// answered and since, the date floorSince found. A grant is carried only when authorise refused nothing.
func floorRefusal(current, floor string, since time.Time, authorised coreent.GrantValue, authErr error) error {
	//: Not entitled either: say why, and hand over no grant to misread.
	if authErr != nil {
		//: Refused for the version, with the other reason beside it.
		return &UpdateRequiredError{Current: current, Required: floor, GrantErr: authErr, Since: since}
	}
	//: Entitled but for the version.
	return &UpdateRequiredError{Current: current, Required: floor, Grant: &authorised, Since: since}
}

// floorSince returns when the first recorded raise above current was made, or the zero
// time when that is not known. The first and not the last: every release may raise the
// floor, and a build that is never updated would otherwise never be late.
func floorSince(current string, floors []coreent.FloorValue) time.Time {
	var since time.Time
	//: Every one is read, so their order does not matter.
	for _, raised := range floors {
		//: One the build satisfies, or one that is no version, says nothing of it.
		if !RequiresUpdate(current, raised.Version) {
			//: Look at the others.
			continue
		}
		//: The vendor gave no date, so this build has none to count from.
		if raised.At.IsZero() {
			//: Unknown, whatever the others say.
			return time.Time{}
		}
		//: The first of them.
		if since.IsZero() || raised.At.Before(since) {
			//: Earlier than those already read.
			since = raised.At
		}
	}
	//: Zero when none is above the build.
	return since
}
