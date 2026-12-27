package entitlement

import "time"

// StatusValue is what the last roster this machine cached says of the key it
// names: whose license it is, until when, and how old the answer is.
//
// It is NOT a grant and nothing in this package accepts one in its place. It was
// read without asking for a possession proof, so it does not say the machine holds
// the key, and it is no newer than the roster it came from.
type StatusValue struct {
	// Subject is the client UUID this machine is enrolled as.
	Subject string
	// ExpiresAt closes this subject's own term. The zero value means the roster
	// records no term, which is never an expiry: it is what a caller reads as
	// "no end date".
	ExpiresAt time.Time
	// GraceEndsAt is until when the license still serves after ExpiresAt, and zero when
	// the roster gives no grace.
	GraceEndsAt time.Time
	// State is where the term stood at the instant asked about, by the notice the product
	// chose. It is shown, and gates nothing.
	State TermState
	// RosterIssuedAt is when the vendor signed the roster that says so. It identifies
	// that roster and gives the age of the answer. It does not say when this machine
	// last verified online: a cached roster can have been copied from another one.
	// It is the signed date and not the cache file's, which anybody can set.
	RosterIssuedAt time.Time
	// RosterExpiresAt is when that roster stops being usable offline, and a machine
	// that has not reached an origin by then is refused.
	RosterExpiresAt time.Time
	// RequiredVersion is the lowest version the roster accepts, or empty when it
	// mandates none. It is reported and not enforced here; Verify enforces it.
	RequiredVersion string
}
