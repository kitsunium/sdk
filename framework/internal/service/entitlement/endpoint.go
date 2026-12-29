package entitlement

import (
	"crypto/ed25519"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kitsunium/sdk/internal/kernel/errs"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
)

// maxInstallationBytes caps the installation text, which is one line of the proof.
const maxInstallationBytes int = 64

// EndpointFetch performs one request to an access point: a GET without a body, or a
// POST of a JSON document.
//
// A function for the reason BearerFetch is one, and separate from Getter because a
// roster fetch sends nothing. A replacement has two duties the default holds: it
// follows no redirect, since the proof was signed for one origin, and it ends.
type EndpointFetch func(method, url string, body []byte) (resp *http.Response, err error)

// EndpointValue names the access point a verifier asks before it reads a roster.
//
// The zero value is no access point, and a verifier then behaves as if this type did
// not exist.
type EndpointValue struct {
	// Address is where the access point is, over https. The challenge and the grant are
	// asked under it, at /challenge and /grant. Its origin, in lower case and without
	// the default port, is the audience a machine signs for, so it comes from the build
	// and never from the other side.
	Address string
	// Keys are the raw ed25519 keys its answers may be signed with, in order, so one
	// can be replaced while the other still serves. They are not the roster's.
	Keys [][]byte
	// Installation tells the installations of one subject apart, or is empty. It is
	// signed and sent as it is, at most 64 bytes of printable ASCII, and nothing here
	// reads it.
	Installation string
	// Fetch performs the requests, or is nil for DefaultEndpointFetch. Only a test
	// should need it.
	Fetch EndpointFetch
}

// Validate reports what keeps this access point from ever being asked, joined into
// one error, and nil for one that can be. A zero value is refused: call this on an
// access point that is meant to serve. The keys are judged as WithEndpoint keeps them,
// which is the first four.
//
// The verifier does not refuse a wrong one, it reads the roster instead, so the place
// to learn of it is the product's own suite.
func (e *EndpointValue) Validate() error {
	//: A nil access point is the zero one.
	if e == nil {
		//: The same refusal, not a panic.
		return misconfigured("no access point was supplied")
	}
	var problems []error
	//: Its origin is what a machine signs for.
	if audience, _ := e.location(); audience == "" {
		problems = append(problems, misconfigured("the access point's address is not https://<host> in ASCII with an optional port and path, and nothing else"))
	}
	//: Nothing it answers could be believed. Past maxAnchors a key is dropped.
	if !slices.ContainsFunc(e.Keys[:min(len(e.Keys), maxAnchors)], func(key []byte) bool { return len(key) == ed25519.PublicKeySize }) {
		problems = append(problems, misconfigured("the access point has no ed25519 key to check its answers with among the ones kept"))
	}
	//: It would be a line of the proof.
	if e.Installation != "" && !printable(e.Installation, maxInstallationBytes) {
		problems = append(problems, misconfigured("the installation is not one line of printable ASCII within its bound"))
	}
	//: Join so a caller sees every problem, not the first.
	return errors.Join(problems...)
}

// location is the address in its one spelling: the origin a proof is signed for, and
// the base the two requests are made under. Both are "" for an address that cannot be
// asked.
//
// The origin is in lower case, without the port that https has by default and without
// a final slash. The other side writes it the same way, and a signature allows no
// other spelling.
func (e *EndpointValue) location() (audience, base string) {
	where, parseErr := url.Parse(e.Address)
	//: No scheme but https, since what is asked decides what a machine may run. And no
	//: account, query or fragment: none would be in the audience, and the caller
	//: believes they count.
	if parseErr != nil || where.Scheme != "https" || where.Hostname() == "" ||
		where.User != nil || where.RawQuery != "" || where.ForceQuery || strings.Contains(e.Address, "#") {
		//: Not an address.
		return "", ""
	}
	audience = "https://" + strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(where.Host), ":443"), ":")
	//: A name outside ASCII has several spellings, and it is one line of the proof.
	if !oneLine(audience, maxChallengeBytes) {
		//: Its ASCII form has only one.
		return "", ""
	}
	//: The path is asked under, and not signed.
	return audience, audience + strings.TrimRight(where.EscapedPath(), "/")
}

// oneLine reports whether text is printable and holds no space, as an origin and a
// subject have to be.
func oneLine(text string, limit int) bool {
	//: A name and not a sentence.
	return printable(text, limit) && !strings.Contains(text, " ")
}

// printable reports whether text is one line of printable ASCII, not empty and within
// limit bytes. A line feed inside would make two lines of a proof.
func printable(text string, limit int) bool {
	//: Bounded before it is read, and no control character is ever let through.
	return text != "" && len(text) <= limit &&
		!strings.ContainsFunc(text, func(r rune) bool { return r < ' ' || r > '~' })
}

// WithEndpoint has the verifier ask an access point before it reads a roster.
//
// Both are read at the same time, so that a slow one is not added to the other. The
// signed answer decides when it says something of this machine. When it does not
// answer, or answers without a signature that counts, the last answer it signed is
// used, then the roster. A kept active answer serves for a day at most; a kept refusal
// does not expire, and gives way to a later answer or to a roster signed strictly after
// it that lists the machine.
//
// It needs an Identity that is a MessageSigner. Another one asks nothing, which is not
// an error here, and is still held to an answer kept before. A CI run uses neither.
//
// Without this call nothing changes. The zero value switches it off again, kept answers
// included.
func (s *Service) WithEndpoint(endpoint EndpointValue) *Service {
	endpoint.Keys = anchorList(endpoint.Keys)
	//: The caller may give none.
	if endpoint.Fetch == nil {
		endpoint.Fetch = DefaultEndpointFetch
	}
	s.endpoint = endpoint
	//: Return the receiver so construction reads as one expression.
	return s
}

// endpointVerdict is what the access point says of this machine, whether it said it
// now or before. A nil one is a verifier without an access point.
type endpointVerdict struct {
	// answer is the signed answer that decides, or nil when none does.
	answer *endpointAnswer
	// grant is what an active answer gives.
	grant coreent.GrantValue
	// refusal is what a signed refusal gives, and nil beside a grant.
	refusal error
	// kept is whether the answer was given to an earlier verification.
	kept bool
	// cause is why the access point did not decide now.
	cause error
}

// endpointExchange is what one exchange with the access point came to.
type endpointExchange struct {
	// answer and raw are the authenticated answer and the bytes it came in.
	answer *endpointAnswer
	raw    []byte
	// err is why there is none.
	err error
}

// openExchange starts asking the access point about subject, and returns nil when there
// is nobody to ask.
//
// Goroutine lifecycle: one per call performs the exchange. It ends with the transport's
// own bound, its result never blocks it, and Verify receives it on every path.
func (s *Service) openExchange(subject string) <-chan endpointExchange {
	//: Off, or a run whose seat is the roster's to give.
	if s.endpoint.Address == "" || s.provider() != ciNone {
		//: Exactly the verification without an access point.
		return nil
	}
	under := make(chan endpointExchange, 1)
	go func() {
		//: What stands if the consumer's transport ends the goroutine without returning.
		result := endpointExchange{err: undecided("the transport did not return")}
		//: Deferred, so that it is sent in that case too.
		defer func() { under <- result }()
		result.answer, result.raw, result.err = s.askEndpoint(subject)
	}()
	//: The roster is read meanwhile.
	return under
}

// consultEndpoint waits for the exchange, then falls back to the last answer the access
// point signed. It returns nil when nobody was asked.
func (s *Service) consultEndpoint(under <-chan endpointExchange, subject string, now time.Time) *endpointVerdict {
	//: No access point.
	if under == nil {
		//: Nil decides nothing.
		return nil
	}
	exchange := <-under
	askErr := exchange.err
	//: Signed now, for the challenge just sent.
	if askErr == nil {
		verdict, judgeErr := s.judgeAnswer(exchange.answer, subject, now)
		//: It says something of this machine.
		if judgeErr == nil {
			s.keepAnswer(exchange.raw, exchange.answer, subject)
			//: The first in the order.
			return verdict
		}
		askErr = judgeErr
	}
	//: Nothing now: what it said last, judged by the same rules.
	if held := s.heldAnswer(subject); held != nil && held.servesAt(now) {
		verdict, judgeErr := s.judgeAnswer(held, subject, now)
		//: Still good.
		if judgeErr == nil {
			verdict.kept, verdict.cause = true, askErr
			//: Beside a refusal the grant stays zero.
			verdict.grant.Offline = verdict.refusal == nil
			//: The second in the order.
			return verdict
		}
	}
	//: The roster decides, and the reason travels with its refusal.
	return &endpointVerdict{cause: askErr}
}

// judgeAnswer turns an answer that is about subject into a grant or a refusal, or says
// why it is neither.
func (s *Service) judgeAnswer(answer *endpointAnswer, subject string, now time.Time) (verdict *endpointVerdict, err error) {
	//: What the signature says, and nothing the status does not.
	switch answer.Status {
	//: Taken back: renewing would not be enough.
	case answerRevoked:
		//: A refusal is about the subject, whatever key it holds.
		return &endpointVerdict{answer: answer, refusal: refuse(coreent.ErrRevoked,
			errs.String("stage", endpointStage),
			errs.String("subject", subject))}, nil
	//: Its term is over. A grace beside it is not read: the access point says active
	//: for as long as the license serves, and a signed no is never made a yes here.
	case answerExpired:
		//: Refuse with the date, as for a roster.
		return &endpointVerdict{answer: answer, refusal: refuse(coreent.ErrLicenseExpired,
			errs.String("stage", endpointStage),
			errs.String("subject", subject),
			errs.String("expired_at", answer.ExpiresAt.UTC().Format(time.RFC3339)))}, nil
	//: In force, for a machine that holds the key.
	case answerActive:
		graceEnds, graceErr := readGraceEnd(answer.GraceEndsAt)
		//: Signed, and not a date.
		if graceErr != nil {
			//: The roster decides.
			return nil, graceErr
		}
		term := coreent.TermOf(answer.ExpiresAt, graceEnds)
		deadline := coreent.GrantDeadline(now, answer.ValidUntil, term.EndsAt())
		//: A grant that is over at its birth would read as entitled.
		if !now.Before(deadline) {
			//: The clock of this machine is past the answer.
			return nil, undecided("the answer is over by the local clock")
		}
		//: An answer that is copied is of no use without the key it names.
		if holdErr := s.holdsKey(subject, answer.Subject.Fingerprint); holdErr != nil {
			//: The roster may know another key of this machine.
			return nil, holdErr
		}
		//: Bounded by the answer, and by the term it states with its grace.
		return &endpointVerdict{answer: answer, grant: coreent.GrantValue{
			Subject: subject, VerifiedAt: now, NotAfter: deadline, Endpoint: true,
			State: term.State(now, s.expiryNotice), ExpiresAt: term.ExpiresAt, GraceEndsAt: term.GraceEndsAt,
			Rights: readRights(answer.Rights), Seats: readSeats(answer.Seats),
			ReportID: string(answer.ReportID),
		}}, nil
	}
	//: A word a later access point may know. It is never a yes, nor a "no" this build
	//: can name.
	return nil, undecided("a status this build does not know")
}

// holdsKey requires that this machine presents the key an answer names, and holds it.
func (s *Service) holdsKey(subject, fingerprint string) error {
	present, printErr := s.identity.Fingerprint(subject)
	//: No published half, so nothing to compare.
	if printErr != nil {
		//: Classified, since the identity's own refusal would read as the verdict.
		return classifyForeign(coreent.ErrRosterUnreachable, printErr, errs.String("stage", endpointStage))
	}
	//: The same byte equality as with a roster, and an absent name matches nothing.
	if fingerprint == "" || present != fingerprint {
		//: Somebody else's answer, or a key replaced since.
		return undecided("the answer names another key than this machine presents")
	}
	//: The private half, bound to that fingerprint when the identity can.
	if proveErr := provePossession(s.identity, subject, fingerprint); proveErr != nil {
		//: Classified for the same reason.
		return classifyForeign(coreent.ErrRosterUnreachable, proveErr, errs.String("stage", endpointStage))
	}
	//: Held.
	return nil
}

// decides reports whether the access point's answer stands beside roster, which is nil
// when none could be read.
func (v *endpointVerdict) decides(roster *coreent.RosterValue) bool {
	//: No access point, or one that said nothing.
	if v == nil || v.answer == nil {
		//: The roster is alone.
		return false
	}
	//: Asked now, which holds over a later roster too, or nothing to compare a kept
	//: answer with.
	if !v.kept || roster == nil {
		//: The first in the order.
		return true
	}
	_, lookupErr := roster.SubjectFor(v.answer.Subject.ID)
	//: A kept refusal gives way to a roster signed after it that lists the subject, and
	//: to nothing else: cutting the access point off must not bring back what it took
	//: away, and a roster without the subject has no better reason to give.
	if v.refusal != nil {
		//: A roster of the same instant is not a later word.
		return lookupErr != nil || !roster.IssuedAt.After(v.answer.IssuedAt)
	}
	//: A kept yes gives way to a roster that has dropped the subject since.
	return lookupErr == nil || roster.IssuedAt.Before(v.answer.IssuedAt)
}

// withoutRoster is the answer when no roster could be read: the access point's, or the
// roster's failure with what the access point said beside it.
func (v *endpointVerdict) withoutRoster(rosterErr error) (grant coreent.GrantValue, err error) {
	//: A roster nobody could read takes nothing back.
	if v.decides(nil) {
		//: Entitled, or refused by a signature.
		return v.grant, v.refusal
	}
	//: Without an access point the error is untouched.
	if v == nil {
		//: Propagate the unreachable, forged or stale roster.
		return coreent.GrantValue{}, rosterErr
	}
	//: The same refusal, naming both halves of the outage.
	return coreent.GrantValue{}, annotate(rosterErr, errs.String("endpoint", particulars(v.cause)))
}
