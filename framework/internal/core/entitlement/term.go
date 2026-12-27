package entitlement

import "time"

const (
	// TermActive is a term with nothing to announce: its end is not near, or it has none.
	TermActive TermState = iota
	// TermExpiringSoon is a term whose end is within the notice the product chose.
	TermExpiringSoon
	// TermInGrace is a term that is over and still serves, until the end of the grace the
	// vendor signed.
	TermInGrace
)

// TermState says where a term stands at the instant it was judged.
//
// It is for telling somebody, and decides nothing: a grant is bounded by its deadline
// whatever the state. The zero value is TermActive, which a refusal's zero grant also
// carries.
type TermState uint8

// TermValue is when an entitlement ends, and until when it serves after that. TermOf
// builds one from the two signed dates, and drops a grace that adds nothing.
type TermValue struct {
	// ExpiresAt is the end of the term, or zero for a term without one.
	ExpiresAt time.Time
	// GraceEndsAt is the end of the grace after it, or zero for none.
	GraceEndsAt time.Time
}

// TermOf reads the two dates a vendor signed.
//
// A grace that does not end after the term adds nothing, and one beside a term without
// an end has nothing to follow. Both are read as no grace: a grace only ever moves an
// end later. The dates come back in UTC, so that two readings of one document compare
// equal.
func TermOf(expiresAt, graceEndsAt time.Time) TermValue {
	term := TermValue{ExpiresAt: expiresAt.UTC()}
	//: The one case where it says something.
	if !expiresAt.IsZero() && graceEndsAt.After(expiresAt) {
		term.GraceEndsAt = graceEndsAt.UTC()
	}
	//: Zero grace otherwise.
	return term
}

// EndsAt is the last instant this term serves, grace included, or zero for a term
// without an end.
func (t TermValue) EndsAt() time.Time {
	//: No grace: the term's own end.
	if t.GraceEndsAt.IsZero() {
		//: Zero when it has none.
		return t.ExpiresAt
	}
	//: The end of the grace.
	return t.GraceEndsAt
}

// Over reports whether this term serves no more at now. Its last instant still does.
func (t TermValue) Over(now time.Time) bool {
	end := t.EndsAt()
	//: Zero is "not recorded", and never a term that closed long ago.
	return !end.IsZero() && now.After(end)
}

// State says where this term stands at now, for a term that is not Over. notice is how
// long before the end it is said to be near, and zero or less is never.
func (t TermValue) State(now time.Time, notice time.Duration) TermState {
	//: Nothing comes to an end.
	if t.ExpiresAt.IsZero() {
		//: Nothing to announce.
		return TermActive
	}
	//: Past the term, and served for its grace alone.
	if now.After(t.ExpiresAt) {
		//: Whatever the notice is.
		return TermInGrace
	}
	//: The first instant of the notice is part of it.
	if notice > 0 && t.ExpiresAt.Sub(now) <= notice {
		//: The end is near.
		return TermExpiringSoon
	}
	//: The end is not near, or nobody asked to be told.
	return TermActive
}
