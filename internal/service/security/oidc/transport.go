package oidc

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	corenet "github.com/kitsunium/sdk/internal/core/net"
	"github.com/kitsunium/sdk/internal/kernel/errs"
	"github.com/kitsunium/sdk/internal/service/net/client"
)

const (
	// callTimeout bounds one call to the provider: a browser is waiting for it.
	callTimeout time.Duration = 10 * time.Second
	// documentRedirects is how many redirects a published document may take, all
	// on its own origin.
	documentRedirects int = 3
	// noRedirects refuses every redirect: a hop would carry a code, a secret or
	// an access token somewhere nobody configured.
	noRedirects int = -1
	// mediaJSON is asked for on every call. GitHub's token endpoint answers in a
	// form encoding without it.
	mediaJSON string = "application/json"
	// mediaForm is the encoding of a token request (RFC 6749 §4.1.3).
	mediaForm string = "application/x-www-form-urlencoded"
)

// transport holds the two guarded clients a provider is called through.
type transport struct {
	// documents reads what the provider publishes; it follows a redirect on the
	// same origin and refuses one to another.
	documents *client.Client
	// direct carries credentials; it follows no redirect.
	direct *client.Client
}

// newTransport builds both clients under one TLS identity.
func newTransport(identity corenet.IdentityValue) (calls transport, err error) {
	documents, derr := newClient(identity, documentRedirects, http.MethodGet)
	//: a configuration this package wrote; still typed.
	if derr != nil {
		//: propagate.
		return transport{}, derr
	}
	direct, cerr := newClient(identity, noRedirects, http.MethodGet, http.MethodPost)
	//: a configuration this package wrote; still typed.
	if cerr != nil {
		//: propagate.
		return transport{}, cerr
	}
	//: both guarded.
	return transport{documents: documents, direct: direct}, nil
}

// newClient builds one client that sends the given methods to a secure address
// and nothing else.
func newClient(identity corenet.IdentityValue, redirects int, methods ...string) (guarded *client.Client, err error) {
	allowed := make(map[string]struct{}, len(methods))
	//: the methods this client has a use for.
	for _, method := range methods {
		allowed[method] = struct{}{}
	}
	policy := corenet.PolicyFunc(func(req corenet.RequestValue) error {
		_, known := allowed[req.Method]
		//: judged on every hop, so a redirect cannot leave TLS either.
		if known && (req.Scheme == schemeHTTPS || req.Scheme == schemeHTTP && isLoopback(hostOf(req.Host))) {
			//: allowed.
			return nil
		}
		//: the address is not quoted.
		return errs.Wrap(corenet.RequestDenied, errs.WrapParams{},
			errs.String("why", "the method or the address is not one an OpenID Connect client uses"))
	})
	//: the size cap refuses, it never truncates.
	return client.New(corenet.ClientConfig{
		TotalTimeout:    corenet.DurationValue(callTimeout),
		MaxResponseSize: maxDocumentBytes,
		MaxRedirects:    redirects,
	}, identity, policy, nil)
}

// hostOf strips the port from an authority.
func hostOf(authority string) string {
	//: url.URL knows about brackets.
	return (&url.URL{Host: authority}).Hostname()
}

// fetchDocument reads a published JSON object and the headers it came with.
// member names the document in a refusal.
func (t transport) fetchDocument(ctx context.Context, address, member string) (members document, header http.Header, err error) {
	req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)
	//: the address was parsed when it was configured or discovered.
	if rerr != nil {
		//: the stdlib error quotes the address; the member is enough.
		return nil, nil, metadataInvalid(member, "its address is not usable")
	}
	req.Header.Set("Accept", mediaJSON)
	resp, derr := t.documents.Do(req)
	//: a refusal, a failed call or a status that is not 2xx, typed by the client.
	if derr != nil {
		//: the client's code says which.
		return nil, nil, callRefusal(derr)
	}
	members, ok := readDocument(resp.Body)
	//: a login page, an empty body, a repeated member.
	if !ok {
		//: the body is not quoted.
		return nil, nil, metadataInvalid(member, "it is not a JSON object")
	}
	//: the members and what the provider says of their freshness.
	return members, resp.Header, nil
}

// send makes one call that carries a credential, and returns the JSON object
// it is answered with.
//
// An "error" member is read whatever the status says: RFC 6749 §5.2 answers 400,
// and GitHub answers 200.
func (t transport) send(req *http.Request) (members document, err error) {
	req.Header.Set("Accept", mediaJSON)
	resp, derr := t.direct.Do(req)
	members, ok := readDocument(resp.Body)
	//: the provider's own reason beats the status it came with.
	if ok && members.has("error") {
		code, _ := members.text("error")
		//: a closed list of codes; the description is not copied.
		return nil, providerRefused(code)
	}
	//: a refusal, a failed call or a status that is not 2xx, typed by the client.
	if derr != nil {
		//: the client's code says which.
		return nil, callRefusal(derr)
	}
	//: a form-encoded answer, a page, a signed JWT: not what was asked for.
	if !ok {
		//: the body holds tokens and is not quoted.
		return nil, responseInvalid("body", "it is not a JSON object")
	}
	//: the answer.
	return members, nil
}

// callRefusal is the refusal of a call the client could not complete. A typed
// one is returned as it is. Any other comes from the standard library, whose
// text may quote what the provider sent, an address holding the code included:
// it becomes CallFailed, and the text is dropped.
func callRefusal(err error) error {
	//: written by this SDK, which quotes no value.
	if _, typed := errs.CodeOf(err); typed {
		//: unchanged.
		return err
	}
	//: the two a caller may branch on have a text of their own, and a fixed one.
	for _, cause := range [...]error{context.Canceled, context.DeadlineExceeded} {
		//: the sentinel, never the error that wraps it.
		if errors.Is(err, cause) {
			//: still reachable by errors.Is.
			return errs.Wrap(cause, corenet.CallFailed.Params())
		}
	}
	//: a dial, a handshake, an answer that is not HTTP, a malformed Location.
	return errs.Wrap(corenet.CallFailed, errs.WrapParams{},
		errs.String("why", "the provider was not reached or its answer is not usable"))
}

// newTokenRequest builds a token request (RFC 6749 §4.1.3) with its form in the
// body.
func newTokenRequest(ctx context.Context, address string, form url.Values) (req *http.Request, err error) {
	req, rerr := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(form.Encode()))
	//: the address was parsed when it was configured or discovered.
	if rerr != nil {
		//: the stdlib error is dropped.
		return nil, metadataInvalid("token_endpoint", "it is not usable")
	}
	req.Header.Set("Content-Type", mediaForm)
	//: ready to be authenticated.
	return req, nil
}
