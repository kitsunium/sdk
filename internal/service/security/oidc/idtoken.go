package oidc

import (
	"context"
	"slices"

	jsonv2 "encoding/json/v2"

	coreoidc "github.com/kitsunium/sdk/internal/core/security/oidc"
	"github.com/kitsunium/sdk/internal/core/security/secret"
	coretoken "github.com/kitsunium/sdk/internal/core/security/token"
)

// maxSubjectLen is OpenID Connect Core §2's bound on "sub". It is applied to a
// sign-in, whose subject becomes a key in somebody's database, and not to a token
// no sign-in asked for: a GitLab CI job's subject spells the project's path and
// the ref, which nested groups take past 255. That one is bounded by
// maxIDTokenLen, which the token package checks before it reads a byte.
const maxSubjectLen int = 255

// VerifyIDToken authenticates an ID token and holds it to OpenID Connect Core
// §3.1.3.7. nonce is the one sent in the authorization request.
//
// The signature is checked first, under the configured algorithm and a key the
// provider publishes; then iss, aud, exp, iat, nbf, azp, sub and the nonce. A
// refusal carries this package's code or the token package's, and no claim.
//
// It also serves alone, for a token no sign-in asked for, such as the one a
// GitHub Actions or GitLab CI job presents to a server. Such a token has no
// nonce: set Config.AllowMissingNonce and pass "". Its subject may then be longer
// than the 255 characters a sign-in's is held to: do not store it as a key
// without a bound of your own. The claims its issuer adds
// come back as they were signed, through ClaimsValue.PrivateRaw. What the token
// may do is the caller's decision, and so is refusing one shown twice, by its
// "jti".
//
// A token without a "kid" header is refused, and so is a key set in which no key
// has one: the key is selected by its identifier, never by trying them all.
//
// at_hash is not checked: OpenID Connect Core §3.1.3.8 makes it optional when
// the token comes from the token endpoint, over TLS.
func (p *Provider) VerifyIDToken(ctx context.Context, raw secret.Value, nonce string) (claims coretoken.ClaimsValue, err error) {
	//: a response without one is the caller's most likely mistake.
	if raw.IsZero() {
		//: a verdict of its own.
		return coretoken.ClaimsValue{}, coreoidc.IDTokenMissing
	}
	//: an empty nonce would match a token that has none, silently.
	if nonce == "" && !p.cfg.AllowMissingNonce {
		//: name the argument.
		return coretoken.ClaimsValue{}, parameterInvalid("nonce", "it is empty and AllowMissingNonce is false")
	}
	//: plain OAuth 2.0 endpoints were configured.
	if p.keys == nil {
		//: name the endpoint.
		return coretoken.ClaimsValue{}, endpointMissing("keys")
	}
	verified, verr := p.keys.verify(ctx, raw.RevealString())
	//: nothing the token says is read before this passes.
	if verr != nil {
		//: propagate.
		return coretoken.ClaimsValue{}, verr
	}
	//: the rules OpenID Connect adds to a JWT.
	if cerr := p.checkClaims(verified, nonce); cerr != nil {
		//: propagate; the claims are not returned beside a refusal.
		return coretoken.ClaimsValue{}, cerr
	}
	//: accepted.
	return verified, nil
}

// checkClaims applies OpenID Connect Core §3.1.3.7 to an authenticated token.
// The token package already checked iss, that aud holds this client, exp and
// nbf.
func (p *Provider) checkClaims(claims coretoken.ClaimsValue, nonce string) error {
	subject := claims.Subject()
	//: §2: REQUIRED.
	if subject == "" {
		//: name the claim.
		return claimsInvalid(coretoken.ClaimSubject, "it is absent")
	}
	//: §2: at most 255 ASCII characters, for a sign-in: it sent a nonce.
	if nonce != "" && len(subject) > maxSubjectLen {
		//: name the claim.
		return claimsInvalid(coretoken.ClaimSubject, "it is longer than 255 characters")
	}
	issued := claims.IssuedAt()
	//: §2: REQUIRED.
	if issued.IsZero() {
		//: name the claim.
		return claimsInvalid(coretoken.ClaimIssuedAt, "it is absent")
	}
	//: a token from the future was minted by a broken clock or for later use.
	if issued.After(p.cfg.Clock.Now().Add(p.cfg.Leeway)) {
		//: name the claim.
		return claimsInvalid(coretoken.ClaimIssuedAt, "it is in the future")
	}
	//: rules 3 to 5.
	if aerr := p.checkAudience(claims); aerr != nil {
		//: propagate.
		return aerr
	}
	//: rule 11.
	return p.checkNonce(claims, nonce)
}

// checkAudience applies rules 3 to 5: an audience nobody trusts refuses the
// token, several audiences need an authorized party, and an authorized party is
// this client.
func (p *Provider) checkAudience(claims coretoken.ClaimsValue) error {
	audience := claims.Audience()
	//: another party the token is for could replay it here.
	if slices.ContainsFunc(audience, func(member string) bool {
		//: the token package already saw this client among them.
		return member != p.cfg.ClientID && !slices.Contains(p.cfg.TrustedAudiences, member)
	}) {
		//: name the claim.
		return claimsInvalid(coretoken.ClaimAudience, "it names an audience outside TrustedAudiences")
	}
	party, present, ok := privateText(claims, "azp")
	//: a claim of another type.
	if !ok {
		//: name the claim.
		return claimsInvalid("azp", "it is not a string")
	}
	//: rule 4.
	if !present && len(audience) > 1 {
		//: name the claim.
		return claimsInvalid("azp", "it is absent and the token has several audiences")
	}
	//: rule 5.
	if present && party != p.cfg.ClientID {
		//: name the claim.
		return claimsInvalid("azp", "it names another client")
	}
	//: minted for this client.
	return nil
}

// checkNonce applies rule 11: the token answers the request that sent nonce.
func (p *Provider) checkNonce(claims coretoken.ClaimsValue, nonce string) error {
	carried, present, ok := privateText(claims, "nonce")
	//: absent is tolerated only by name; another type is not a nonce.
	if ok && !present {
		//: the explicit setting.
		if p.cfg.AllowMissingNonce {
			//: accepted without the binding it gives.
			return nil
		}
		//: the default.
		return coreoidc.NonceMissing
	}
	//: no setting accepts the wrong one.
	if !ok || !sameText(carried, nonce) {
		//: a token from another sign-in.
		return coreoidc.NonceMismatch
	}
	//: this sign-in's.
	return nil
}

// privateText reads a claim that must be a string when it is there.
func privateText(claims coretoken.ClaimsValue, name string) (value string, present, ok bool) {
	raw, found := claims.PrivateRaw(name)
	//: absent.
	if !found {
		//: legal here, judged by the caller.
		return "", false, true
	}
	//: jsonv2 refuses a value that is not a string, and reads null as "".
	if err := jsonv2.Unmarshal(raw, &value); err != nil {
		//: the wrong type.
		return "", true, false
	}
	//: present.
	return value, true, true
}
