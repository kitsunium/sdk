package oidc

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	coreoidc "github.com/kitsunium/sdk/internal/core/security/oidc"
	"github.com/kitsunium/sdk/internal/core/security/secret"
)

const (
	// tokenTypeBearer is the one token type this client can use (RFC 6750).
	tokenTypeBearer string = "bearer"
	// maxExpirySeconds bounds expires_in at ten years: past it, the number is a
	// mistake that would overflow an instant.
	maxExpirySeconds int64 = 10 * 365 * 24 * 60 * 60
)

// Exchange trades an authorization code for tokens (RFC 6749 §4.1.3), proving
// with verifier that this client started the flow (RFC 7636 §4.5).
//
// It proves nothing about who came back: a caller that skips a Flow must have
// checked the state first, and must verify the ID token after. A provider that
// issues no ID token, such as GitHub's OAuth applications, leaves
// Tokens.IDToken zero.
func (p *Provider) Exchange(ctx context.Context, code string, verifier secret.Value) (tokens coreoidc.TokensValue, err error) {
	//: a client-credentials client never received a code.
	if p.cfg.RedirectURL == "" {
		//: name the field.
		return coreoidc.TokensValue{}, configInvalid("RedirectURL", "it is empty, so there is no authorization code flow")
	}
	//: refused before a request that could only fail.
	if code == "" {
		//: name the argument.
		return coreoidc.TokensValue{}, parameterInvalid("code", "it is empty")
	}
	//: the same rule as when the challenge was made.
	if verr := checkVerifier(verifier.RevealString()); verr != nil {
		//: propagate.
		return coreoidc.TokensValue{}, verr
	}
	//: the grant's own parameters.
	return p.requestTokens(ctx, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {p.cfg.RedirectURL},
		"code_verifier": {verifier.RevealString()},
	}, p.cfg.Scopes)
}

// ClientCredentials asks for a token for the client itself (RFC 6749 §4.4),
// with no user and no browser. The client must have a secret. With no scope the
// provider applies its default.
func (p *Provider) ClientCredentials(ctx context.Context, scopes ...string) (tokens coreoidc.TokensValue, err error) {
	//: RFC 6749 §4.4: confidential clients only.
	if p.cfg.ClientSecret.IsZero() {
		//: name the field.
		return coreoidc.TokensValue{}, configInvalid("ClientSecret", "the client-credentials grant needs one")
	}
	//: an issuer that only publishes keys grants nothing.
	if p.endpoints.Token == "" {
		//: name the endpoint.
		return coreoidc.TokensValue{}, endpointMissing("token")
	}
	form := url.Values{"grant_type": {"client_credentials"}}
	//: an empty scope parameter is not the same as none.
	if len(scopes) > 0 {
		//: the rule the configured scopes are held to.
		if serr := checkScopes(scopes); serr != nil {
			//: this one came with the call.
			return coreoidc.TokensValue{}, parameterInvalid("scopes", "an entry is not an RFC 6749 §3.3 scope")
		}
		form.Set("scope", strings.Join(scopes, " "))
	}
	//: the grant's own parameters.
	return p.requestTokens(ctx, form, scopes)
}

// requestTokens posts a grant to the token endpoint and reads the answer.
func (p *Provider) requestTokens(ctx context.Context, form url.Values, requested []string) (tokens coreoidc.TokensValue, err error) {
	//: RFC 6749 §2.3.1: the credentials go in the body or in the header.
	if p.auth == coreoidc.ClientAuthPost {
		form.Set("client_id", p.cfg.ClientID)
		//: a public client has no secret to send.
		if !p.cfg.ClientSecret.IsZero() {
			form.Set("client_secret", p.cfg.ClientSecret.RevealString())
		}
	}
	req, rerr := newTokenRequest(ctx, p.endpoints.Token, form)
	//: unreachable once the address was checked; still typed.
	if rerr != nil {
		//: propagate.
		return coreoidc.TokensValue{}, rerr
	}
	//: the header form encodes both halves first, which SetBasicAuth does not.
	if p.auth == coreoidc.ClientAuthBasic {
		req.SetBasicAuth(url.QueryEscape(p.cfg.ClientID), url.QueryEscape(p.cfg.ClientSecret.RevealString()))
	}
	//: read before the call, so a slow answer shortens the token's life.
	asked := p.cfg.Clock.Now()
	members, serr := p.calls.send(req)
	//: refused by the provider, or by the client.
	if serr != nil {
		//: propagate.
		return coreoidc.TokensValue{}, serr
	}
	//: held to RFC 6749 §5.1.
	return readTokens(members, requested, asked)
}

// readTokens reads a successful token response (RFC 6749 §5.1).
func readTokens(members document, requested []string, asked time.Time) (tokens coreoidc.TokensValue, err error) {
	access, ok := members.text("access_token")
	//: the one member that makes the response a success.
	if !ok || access == "" {
		//: name the member.
		return coreoidc.TokensValue{}, responseInvalid("access_token", "it is absent or not a string")
	}
	kind, ok := members.text("token_type")
	//: RFC 6749 §7.1: a client must not use a token whose type it does not know.
	if !ok || !strings.EqualFold(kind, tokenTypeBearer) {
		//: name the member.
		return coreoidc.TokensValue{}, responseInvalid("token_type", "it is not Bearer")
	}
	refresh, refreshOK := members.text("refresh_token")
	idToken, idOK := members.text("id_token")
	granted, scopeOK := members.text("scope")
	//: the optional members may be absent, not of another type.
	if !refreshOK || !idOK || !scopeOK {
		//: one refusal for the three.
		return coreoidc.TokensValue{}, responseInvalid("refresh_token, id_token or scope", "it is not a string")
	}
	expiry, eerr := readExpiry(members, asked)
	//: a number that is no duration.
	if eerr != nil {
		//: propagate.
		return coreoidc.TokensValue{}, eerr
	}
	scopes := slices.Clone(requested)
	//: absent means "as requested"; present and empty means none (RFC 6749 §5.1).
	if members.has("scope") {
		scopes = splitScopes(granted, requested)
	}
	//: every token goes straight into the redacting type.
	return coreoidc.TokensValue{
		Access: secret.FromString(access), Refresh: secretOrZero(refresh), IDToken: secretOrZero(idToken),
		Scopes: scopes, Expiry: expiry,
	}, nil
}

// secretOrZero wraps text, or returns the zero secret for an absent member.
func secretOrZero(text string) secret.Value {
	//: IsZero is how a caller asks whether the token came.
	if text == "" {
		//: absent.
		return secret.Value{}
	}
	//: present.
	return secret.FromString(text)
}

// readExpiry turns expires_in into an instant, zero when it is absent.
func readExpiry(members document, asked time.Time) (expiry time.Time, err error) {
	//: RECOMMENDED, so its absence is legal.
	if !members.has("expires_in") {
		//: unknown.
		return time.Time{}, nil
	}
	seconds, perr := strconv.ParseInt(string(members["expires_in"]), 10, 64)
	//: a string, a fraction, a negative or an absurd number.
	if perr != nil || seconds < 0 || seconds > maxExpirySeconds {
		//: name the member.
		return time.Time{}, responseInvalid("expires_in", "it is not a number of seconds")
	}
	//: counted from the request.
	return asked.Add(time.Duration(seconds) * time.Second), nil
}

// splitScopes splits the granted scopes. RFC 6749 §3.3 separates them with
// spaces; GitHub uses commas, which RFC 6749 allows INSIDE a scope. So a comma
// separates only when no requested scope holds one.
func splitScopes(granted string, requested []string) []string {
	commas := !slices.ContainsFunc(requested, func(scope string) bool { return strings.Contains(scope, ",") })
	//: FieldsFunc drops the empty entries both spellings can leave.
	scopes := strings.FieldsFunc(granted, func(r rune) bool { return r == ' ' || r == ',' && commas })
	//: nothing granted is nil, as it is when nothing was requested.
	if len(scopes) == 0 {
		//: no scope at all.
		return nil
	}
	//: as the provider spelled them.
	return scopes
}
