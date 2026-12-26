package entitlement

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/kitsunium/sdk/internal/kernel/errs"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
)

const (
	// endpointStage names the access point in the fields of a refusal.
	endpointStage string = "endpoint"
	// challengePath is where a challenge is asked, under the address.
	challengePath string = "/challenge"
	// grantPath is where a signed challenge is answered.
	grantPath string = "/grant"
	// proofPurpose follows the product's name on the first line a machine signs, so
	// that a signature made for anything else is no proof, and a proof is nothing else.
	proofPurpose string = " licence v1 device proof"
	// answerPurpose does the same for what the access point signs.
	answerPurpose string = " licence v1 grant"
	// maxEndpointBytes caps an answer, which is well under 4 KiB.
	maxEndpointBytes int64 = 64 << 10
	// maxChallengeBytes caps a challenge, which is one line of the proof.
	maxChallengeBytes int = 512
)

// challengeAnswer is what the access point answers first.
type challengeAnswer struct {
	// Challenge is signed as it is.
	Challenge string `json:"challenge"`
}

// grantRequest is what a machine sends to be told of its license.
type grantRequest struct {
	// Challenge is the one just given.
	Challenge string `json:"challenge"`
	// DeviceID is the subject that signs.
	DeviceID string `json:"deviceId"`
	// SubjectID is the subject asked about, which is the same one.
	SubjectID string `json:"subjectId"`
	// Installation is the caller's own text, left out when there is none.
	Installation string `json:"installation,omitempty"`
	// PublicKey is the raw key that signed.
	PublicKey []byte `json:"publicKey"`
	// Signature covers proofMessage.
	Signature []byte `json:"signature"`
}

// DefaultEndpointFetch is the transport an access point is asked with.
//
// It follows no redirect: a proof is signed for one origin, and a 3xx is an answer
// that says nothing. It uses http.DefaultTransport, which honours HTTPS_PROXY, for the
// reason the roster fetch does.
func DefaultEndpointFetch(method, url string, body []byte) (resp *http.Response, err error) {
	req, reqErr := http.NewRequest(method, url, bytes.NewReader(body))
	//: A request we cannot build is one we cannot send.
	if reqErr != nil {
		//: Report it as an access point that could not be asked.
		return nil, classify(coreent.ErrRosterUnreachable, reqErr, errs.String("stage", endpointStage))
	}
	req.Header.Set("Accept", "application/json")
	//: Only the grant sends a document.
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{
		Timeout: fetchTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			//: Hand the 3xx back, which is not a 200.
			return http.ErrUseLastResponse
		},
	}
	//: Return whatever was answered; nothing here trusts it.
	return client.Do(req)
}

// proofMessage is what a machine signs: six lines, each ended by a line feed, which
// none of them can hold.
func proofMessage(product, audience, challenge, subject, installation string) []byte {
	//: The machine asks about itself, so the subject is there twice.
	return []byte(strings.Join([]string{product + proofPurpose, audience, challenge, subject, subject, installation, ""}, "\n"))
}

// answerMessage is what the access point signs: its purpose, then the bytes it sent.
func answerMessage(product string, grant []byte) []byte {
	//: Never a document written again from what was read.
	return append([]byte(product+answerPurpose+"\n"), grant...)
}

// askEndpoint asks for a challenge, signs it, and returns the answer with the bytes it
// came in. Every error says "cannot tell".
func (s *Service) askEndpoint(subject string) (answer *endpointAnswer, raw []byte, err error) {
	signer, signs := s.identity.(coreent.MessageSigner)
	//: Asking could only waste the challenge.
	if !signs {
		//: Said in the fields of whatever refuses next.
		return nil, nil, undecided("the identity signs nothing another party could check")
	}
	//: An address nobody could sign for, or a line that is two.
	if configErr := s.endpoint.Validate(); configErr != nil || !oneLine(subject, maxChallengeBytes) {
		//: The product's suite is where the details are.
		return nil, nil, undecided("the access point is misconfigured")
	}

	given, challengeErr := s.endpointRequest(http.MethodGet, challengePath, nil)
	//: No challenge, so nothing to sign.
	if challengeErr != nil {
		//: Propagate the outage.
		return nil, nil, challengeErr
	}
	var asked challengeAnswer
	//: A proxy's page is not a challenge, and one of two lines is not signed.
	if decodeErr := json.Unmarshal(given, &asked); decodeErr != nil || !printable(asked.Challenge, maxChallengeBytes) {
		//: Nothing is signed that does not have the expected form.
		return nil, nil, undecided("no challenge in the answer")
	}

	audience, _ := s.endpoint.location()
	message := proofMessage(s.product.Label(), audience, asked.Challenge, subject, s.endpoint.Installation)
	public, signature, signErr := signer.SignMessage(subject, message)
	//: A key that cannot sign cannot be proven to anybody.
	if signErr != nil {
		//: classifyForeign: the identity is the consumer's.
		return nil, nil, classifyForeign(coreent.ErrRosterUnreachable, signErr, errs.String("stage", endpointStage))
	}
	body, encodeErr := json.Marshal(grantRequest{
		Challenge: asked.Challenge, DeviceID: subject, SubjectID: subject,
		Installation: s.endpoint.Installation, PublicKey: public, Signature: signature,
	})
	//: Texts and bytes always encode; the refusal is for the reader.
	if encodeErr != nil {
		//: Report it as an access point that could not be asked.
		return nil, nil, classify(coreent.ErrRosterUnreachable, encodeErr, errs.String("stage", endpointStage))
	}
	raw, grantErr := s.endpointRequest(http.MethodPost, grantPath, body)
	//: Refused without a signature, which refuses nothing.
	if grantErr != nil {
		//: Propagate the status it answered with.
		return nil, nil, grantErr
	}
	answer, openErr := s.openAnswer(raw, subject)
	//: Not signed, or not about this machine.
	if openErr != nil {
		//: Propagate what is wrong with it.
		return nil, nil, openErr
	}
	//: An answer to an earlier question is not one to this question.
	if answer.Challenge != asked.Challenge {
		//: A genuine answer, replayed.
		return nil, nil, undecided("the answer is to another challenge")
	}
	//: Signed, ours, and given now.
	return answer, raw, nil
}

// endpointRequest performs one request and returns the body of a 200.
func (s *Service) endpointRequest(method, path string, body []byte) (answered []byte, err error) {
	_, base := s.endpoint.location()
	resp, fetchErr := s.endpoint.Fetch(method, base+path, body)
	//: A transport failure decides nothing.
	if fetchErr != nil {
		//: classifyForeign: the transport can be the consumer's.
		return nil, classifyForeign(coreent.ErrRosterUnreachable, fetchErr,
			errs.String("stage", endpointStage),
			errs.String("path", path))
	}
	//: Prevent a leaked connection on every path.
	defer closeBestEffort(resp.Body, path)
	//: 401 and 403 included: no signature, no decision.
	if resp.StatusCode != http.StatusOK {
		//: The status is what an operator acts on.
		return nil, refuse(coreent.ErrRosterUnreachable,
			errs.String("stage", endpointStage),
			errs.String("path", path),
			errs.Int("status", resp.StatusCode))
	}
	//: One byte past the cap, so that "at" and "over" are told apart.
	answered, readErr := io.ReadAll(io.LimitReader(resp.Body, maxEndpointBytes+1))
	//: Half an answer cannot be authenticated.
	if readErr != nil {
		//: Report the unusable answer.
		return nil, classifyForeign(coreent.ErrRosterUnreachable, readErr,
			errs.String("stage", endpointStage),
			errs.String("path", path))
	}
	//: Nothing an access point answers is that long.
	if int64(len(answered)) > maxEndpointBytes {
		//: Refuse to read further.
		return nil, undecided("the answer is past the cap")
	}
	//: Still entirely untrusted.
	return answered, nil
}

// undecided is an access point that says nothing of this machine, and why. It borrows
// the one sentinel that means "cannot decide", and is never a verdict of its own.
func undecided(condition string) error {
	//: It ends in the fields of the roster's refusal.
	return refuse(coreent.ErrRosterUnreachable,
		errs.String("stage", endpointStage),
		errs.String("condition", condition))
}
