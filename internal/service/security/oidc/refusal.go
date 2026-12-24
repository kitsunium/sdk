package oidc

import (
	coreoidc "github.com/kitsunium/sdk/internal/core/security/oidc"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

// configInvalid is ConfigInvalid naming a field and what is wrong with it.
func configInvalid(field, why string) error {
	//: the field's name, never its value: one of them is a secret.
	return errs.Wrap(coreoidc.ConfigInvalid, errs.WrapParams{},
		errs.String("field", field), errs.String("why", why))
}

// parameterInvalid is ParameterInvalid naming a call argument.
func parameterInvalid(parameter, why string) error {
	//: the argument's name, never its value.
	return errs.Wrap(coreoidc.ParameterInvalid, errs.WrapParams{},
		errs.String("parameter", parameter), errs.String("why", why))
}

// metadataInvalid is MetadataInvalid naming a member of a published document.
func metadataInvalid(member, why string) error {
	//: the member's name is the specification's.
	return errs.Wrap(coreoidc.MetadataInvalid, errs.WrapParams{},
		errs.String("member", member), errs.String("why", why))
}

// responseInvalid is ResponseInvalid naming a member of a token or userinfo
// response. The decoder's own error is dropped: it can quote the response.
func responseInvalid(member, why string) error {
	//: the member's name is the specification's.
	return errs.Wrap(coreoidc.ResponseInvalid, errs.WrapParams{},
		errs.String("member", member), errs.String("why", why))
}

// claimsInvalid is ClaimsInvalid naming a claim of an authenticated ID token.
func claimsInvalid(claim, why string) error {
	//: the claim's name, never its value.
	return errs.Wrap(coreoidc.ClaimsInvalid, errs.WrapParams{},
		errs.String("claim", claim), errs.String("why", why))
}

// providerErrors are the error codes a refusal may repeat: those RFC 6749
// §4.1.2.1 and §5.2 and OpenID Connect Core §3.1.2.6 register, and those GitHub
// documents. An unlisted code is the provider's free text, and free text can
// hold anything it was sent.
var providerErrors = map[string]struct{}{
	"invalid_request": {}, "unauthorized_client": {}, "access_denied": {},
	"unsupported_response_type": {}, "invalid_scope": {}, "server_error": {},
	"temporarily_unavailable": {}, "invalid_client": {}, "invalid_grant": {},
	"unsupported_grant_type": {}, "interaction_required": {}, "login_required": {},
	"account_selection_required": {}, "consent_required": {},
	"invalid_request_uri": {}, "invalid_request_object": {},
	"request_not_supported": {}, "request_uri_not_supported": {},
	"registration_not_supported": {}, "application_suspended": {},
	"redirect_uri_mismatch": {}, "incorrect_client_credentials": {},
	"bad_verification_code": {}, "unverified_user_email": {},
}

// providerRefused is ProviderRefused carrying the provider's code when it is a
// known one.
func providerRefused(code string) error {
	//: anything else is replaced, not truncated.
	if _, known := providerErrors[code]; !known {
		code = "other"
	}
	//: the description stays with the provider.
	return errs.Wrap(coreoidc.ProviderRefused, errs.WrapParams{}, errs.String("provider_error", code))
}
