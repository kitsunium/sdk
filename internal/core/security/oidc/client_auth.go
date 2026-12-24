package oidc

// ClientAuth is how a client proves itself at the token endpoint (OpenID
// Connect Core §9).
type ClientAuth uint8

const (
	// ClientAuthAuto takes the method from discovery: client_secret_basic when
	// the provider offers it or says nothing, since RFC 6749 §2.3.1 makes it the
	// one every server supports, and client_secret_post otherwise. A client with
	// no secret sends its identifier alone.
	ClientAuthAuto ClientAuth = iota
	// ClientAuthBasic sends the credentials in the Authorization header.
	ClientAuthBasic
	// ClientAuthPost sends the credentials in the request body.
	ClientAuthPost
)

// String reports the registered name of the method, or "auto".
func (a ClientAuth) String() string {
	//: one name per method.
	switch a {
	//: chosen from discovery.
	case ClientAuthAuto:
		//: not a registered name: it is never sent.
		return "auto"
	//: RFC 6749 §2.3.1, the header form.
	case ClientAuthBasic:
		//: the registered name.
		return "client_secret_basic"
	//: RFC 6749 §2.3.1, the body form.
	case ClientAuthPost:
		//: the registered name.
		return "client_secret_post"
	//: any other value.
	default:
		//: matches no method.
		return "unknown"
	}
}

// Known reports whether a is one of the declared methods.
func (a ClientAuth) Known() bool {
	//: the enum is contiguous.
	return a <= ClientAuthPost
}
