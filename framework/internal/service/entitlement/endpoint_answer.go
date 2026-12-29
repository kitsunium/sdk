package entitlement

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
)

const (
	// answerActive is a license in force, or one in the grace that follows its term.
	answerActive string = "active"
	// answerExpired is one whose term is over, and its grace too.
	answerExpired string = "expired"
	// answerRevoked is one that was taken back.
	answerRevoked string = "revoked"
	// answerDevice is the kind of an answer about a machine. Another kind is about
	// something else that bears the same identifier.
	answerDevice string = "device"
	// maxReportIDBytes bounds the identifier an answer may give a license.
	maxReportIDBytes int = 128
	// reportIDSeparators are what an identifier may hold but not begin with.
	reportIDSeparators string = "._-"
	// reportIDAlphabet is every byte an identifier may hold: the ASCII letters and
	// digits, and the separators.
	reportIDAlphabet string = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789" + reportIDSeparators
)

// reportID is the identifier an answer gives a license, or "" for none.
type reportID string

// UnmarshalJSON reads the identifier, and reads as none a value that is not a text,
// and a text isReportID refuses. It never fails: the identifier authorises nothing, so it
// cannot be what has an answer refused.
func (r *reportID) UnmarshalJSON(data []byte) error {
	var text string
	//: Not a text, or not one to hand a caller.
	if decodeErr := json.Unmarshal(data, &text); decodeErr != nil || !isReportID(text) {
		text = ""
	}
	*r = reportID(text)
	//: The rest of the answer stands.
	return nil
}

// isReportID reports whether text is 1 to maxReportIDBytes ASCII letters, digits,
// '.', '_' and '-', the first a letter or a digit. A product writes it into
// documents and may name a file or a link after it, so it is held to what is inert
// in each.
func isReportID(text string) bool {
	//: empty or too long is none; the rest is a matter of its bytes.
	return text != "" && len(text) <= maxReportIDBytes && isInert(text)
}

// isInert reports whether text, which is not empty, begins with no separator and
// holds no byte outside the alphabet of an identifier.
func isInert(text string) bool {
	//: every byte of the alphabet is ASCII, so trimming it leaves nothing.
	return strings.IndexByte(reportIDSeparators, text[0]) < 0 && strings.Trim(text, reportIDAlphabet) == ""
}

// endpointEnvelope is an answer as it travels: the signed bytes and the signature.
type endpointEnvelope struct {
	// Grant is the signed document.
	Grant []byte `json:"grant"`
	// Signature covers answerMessage of those bytes.
	Signature []byte `json:"signature"`
}

// endpointAnswer is the signed document. A member it does not name is ignored, so an
// access point can add one.
type endpointAnswer struct {
	// Audience is the service that answers.
	Audience string `json:"audience"`
	// Challenge is the one it answers.
	Challenge string `json:"challenge"`
	// Subject is who it is about.
	Subject answerSubject `json:"subject"`
	// Status is what the license is worth.
	Status string `json:"status"`
	// ExpiresAt is the end of its term, or zero for none stated.
	ExpiresAt time.Time `json:"expiresAt"`
	// GraceEndsAt is until when it serves after that, held apart so that one that cannot
	// be read does not lose a refusal. It is read beside answerActive alone: an answer
	// that refuses is not undone by a date.
	GraceEndsAt json.RawMessage `json:"graceEndsAt,omitempty"`
	// Rights is the list of rights, held apart so that one that cannot be read refuses
	// rights and not the answer. The roster would decide in its place, and it lists none.
	Rights json.RawMessage `json:"rights,omitempty"`
	// Seats is the number of seats, held apart for the same reason.
	Seats json.RawMessage `json:"seats,omitempty"`
	// IssuedAt is when it was signed.
	IssuedAt time.Time `json:"issuedAt"`
	// ValidUntil is until when it may be used without asking again.
	ValidUntil time.Time `json:"validUntil"`
	// ReportID is what the documents written under the license may carry, or empty.
	ReportID reportID `json:"reportId,omitempty"`
}

// answerSubject is who an answer is about.
type answerSubject struct {
	// Kind is answerDevice.
	Kind string `json:"kind"`
	// ID is the subject.
	ID string `json:"id"`
	// Fingerprint is the enrolled key's, spelled as in a roster.
	Fingerprint string `json:"fingerprint"`
}

// openAnswer authenticates an answer and requires that it is this access point's,
// about subject, and good for no longer than a roster. It does not read the clock, nor
// compare the challenge, which only the verification that asked can do.
func (s *Service) openAnswer(raw []byte, subject string) (answer *endpointAnswer, err error) {
	var envelope endpointEnvelope
	//: Two halves named alike would let two readers check two documents.
	if _, twice := checkNoDuplicateNames(raw); twice {
		//: Read as no answer.
		return nil, undecided("one member named twice in the answer")
	}
	//: A proxy's page, or anything that is not an answer.
	if decodeErr := json.Unmarshal(raw, &envelope); decodeErr != nil {
		//: Nothing to authenticate.
		return nil, undecided("the answer is not an envelope")
	}
	message := answerMessage(s.product.Label(), envelope.Grant)
	//: Before anything in it is read.
	if !slices.ContainsFunc(s.endpoint.Keys, func(key []byte) bool { return verifiedBy(key, message, envelope.Signature) }) {
		//: Changed on the way, or signed by somebody else.
		return nil, undecided("no key of the access point signed the answer")
	}
	answer = &endpointAnswer{}
	//: Signed, and still not a document this build reads.
	if decodeErr := json.Unmarshal(envelope.Grant, answer); decodeErr != nil {
		//: Read as no answer.
		return nil, undecided("the signed document cannot be read")
	}
	audience, _ := s.endpoint.location()
	//: The same key may serve other origins and other machines.
	if answer.Audience != audience || answer.Subject.Kind != answerDevice || answer.Subject.ID != subject {
		//: Genuine, and not ours.
		return nil, undecided("the answer is about somebody else")
	}
	//: No signature makes an answer last longer than a roster does.
	if answer.IssuedAt.IsZero() || answer.ValidUntil.Before(answer.IssuedAt) || answer.ValidUntil.Sub(answer.IssuedAt) > coreent.RosterLifetime {
		//: A bound this build does not take from the other side.
		return nil, undecided("the answer's window is not one of a day at most")
	}
	//: Authentic, and about this machine.
	return answer, nil
}

// readGraceEnd reads the end of the grace an answer carries, or zero when it carries none.
// One that is not a date is an error.
func readGraceEnd(signed json.RawMessage) (graceEnds time.Time, err error) {
	//: Absent, as the access point leaves it when there is no grace.
	if signed == nil {
		//: No grace.
		return time.Time{}, nil
	}
	//: A null leaves it zero.
	if dateErr := json.Unmarshal(signed, &graceEnds); dateErr != nil {
		//: What was signed cannot be told, so nothing is granted on it.
		return time.Time{}, undecided("the end of the grace cannot be read")
	}
	//: As signed.
	return graceEnds, nil
}

// readRights reads the list of rights an answer carries. Absent is no list. Anything else
// is one: null, or what is not a list of texts, names nothing and so grants nothing.
func readRights(signed json.RawMessage) coreent.RightsValue {
	//: A service that knows no rights.
	if signed == nil {
		//: Nothing is restricted.
		return coreent.RightsValue{}
	}
	var names []string
	//: The vendor meant to restrict, and what it named cannot be told.
	if listErr := json.Unmarshal(signed, &names); listErr != nil {
		//: Not the names read before the wrong one.
		return coreent.NewRightsValue()
	}
	//: As signed. A null leaves no name.
	return coreent.NewRightsValue(names...)
}

// readSeats reads the number of seats an answer carries, or zero when no positive whole
// number is there.
func readSeats(signed json.RawMessage) int {
	var seats int
	//: Absent, or not a whole number.
	if seatsErr := json.Unmarshal(signed, &seats); seatsErr != nil || seats < 0 {
		//: Not known.
		return 0
	}
	//: As signed.
	return seats
}

// servesAt reports whether an answer that was kept may be judged again. A refusal has
// no end of its own here: what ends it is a later answer, or a roster signed after it.
func (a *endpointAnswer) servesAt(now time.Time) bool {
	//: A clock before the signature is one that went back.
	return a.Status != answerActive || !now.Before(a.IssuedAt.Add(-clockSkew))
}

// supersedes reports whether an answer replaces the one kept: it was signed later, or
// at the same instant without giving back what that one refuses. Dates have seconds, so
// two answers can share one.
func (a *endpointAnswer) supersedes(kept *endpointAnswer) bool {
	//: The first.
	if kept == nil {
		//: Nothing to compare with.
		return true
	}
	//: The same instant.
	if a.IssuedAt.Equal(kept.IssuedAt) {
		//: A refusal is not undone by a tie.
		return a.Status != answerActive || kept.Status == answerActive
	}
	//: Verifications can end out of order.
	return a.IssuedAt.After(kept.IssuedAt)
}
