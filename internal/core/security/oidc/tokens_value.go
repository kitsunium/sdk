package oidc

import (
	"time"

	"github.com/kitsunium/sdk/internal/core/security/secret"
)

// TokensValue is a successful answer of the token endpoint (RFC 6749 §5.1).
//
// Every token is a secret.Value: printing, logging or encoding the struct shows
// that a token is there and never which.
type TokensValue struct {
	// Access is the access token, always present.
	Access secret.Value
	// Refresh is the refresh token, zero when the provider issued none. This
	// client stores it for nobody and never uses it.
	Refresh secret.Value
	// IDToken is the raw ID token, zero when the provider sent none. It proves
	// nothing until VerifyIDToken accepts it.
	IDToken secret.Value
	// Scopes are the scopes granted, which may be fewer than those requested.
	// When the provider does not say, they are the requested ones (RFC 6749
	// §5.1).
	Scopes []string
	// Expiry is when the access token stops working, zero when the provider does
	// not say.
	Expiry time.Time
}
