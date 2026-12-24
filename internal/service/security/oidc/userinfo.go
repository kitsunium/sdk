package oidc

import (
	"context"
	"net/http"

	coreoidc "github.com/kitsunium/sdk/internal/core/security/oidc"
	"github.com/kitsunium/sdk/internal/core/security/secret"
	coretoken "github.com/kitsunium/sdk/internal/core/security/token"
)

// UserInfo reads the claims the provider serves about the user access was
// issued for (OpenID Connect Core §5.3). subject is the ID token's "sub", and
// an answer about anybody else is refused (§5.3.2).
//
// The response is trusted because it came over TLS from the configured address;
// it is not signed, and a provider that signs it answers with something this
// client refuses.
func (p *Provider) UserInfo(ctx context.Context, access secret.Value, subject string) (claims coretoken.ClaimsValue, err error) {
	//: GitHub publishes none.
	if p.endpoints.UserInfo == "" {
		//: name the endpoint.
		return coretoken.ClaimsValue{}, endpointMissing("userinfo")
	}
	//: without a subject there is nothing to compare the answer with.
	if subject == "" {
		//: name the argument.
		return coretoken.ClaimsValue{}, parameterInvalid("subject", "it is empty")
	}
	//: refused before a request that could only fail.
	if access.IsZero() {
		//: name the argument.
		return coretoken.ClaimsValue{}, parameterInvalid("access", "it is empty")
	}
	req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, p.endpoints.UserInfo, http.NoBody)
	//: unreachable once the address was checked; still typed.
	if rerr != nil {
		//: the member only.
		return coretoken.ClaimsValue{}, metadataInvalid("userinfo_endpoint", "it is not usable")
	}
	//: RFC 6750 §2.1: the header, never the query.
	req.Header.Set("Authorization", "Bearer "+access.RevealString())
	members, serr := p.calls.send(req)
	//: refused by the provider, or by the client.
	if serr != nil {
		//: propagate.
		return coretoken.ClaimsValue{}, serr
	}
	answered, ok := members.text(coretoken.ClaimSubject)
	//: §5.3.2: MUST match exactly, or the values MUST NOT be used.
	if !ok || !sameText(answered, subject) {
		//: neither subject is quoted.
		return coretoken.ClaimsValue{}, coreoidc.SubjectMismatch
	}
	//: the same type VerifyIDToken returns, so one reader serves both.
	return claimsOf(members, answered)
}

// claimsOf renders a userinfo object as a claim set: the subject, and every
// member that is not a registered JWT claim.
func claimsOf(members document, subject string) (claims coretoken.ClaimsValue, err error) {
	built := coretoken.NewClaimsValue().WithSubject(subject)
	//: a registered name means something about a token, and this is none.
	for name, raw := range members {
		//: the subject is set above; the others are dropped.
		if coretoken.IsRegisteredClaim(name) {
			continue
		}
		next, werr := built.WithPrivateRaw(name, raw)
		//: an empty name, or more members than a claim set holds.
		if werr != nil {
			//: name the document.
			return coretoken.ClaimsValue{}, responseInvalid("userinfo", "it does not fit a claim set")
		}
		built = next
	}
	//: complete.
	return built, nil
}
