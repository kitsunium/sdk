package oidc

import (
	"net/netip"
	"net/url"
	"strings"

	coreoidc "github.com/kitsunium/sdk/internal/core/security/oidc"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

const (
	// schemeHTTPS is the only scheme accepted outside a loopback host.
	schemeHTTPS string = "https"
	// schemeHTTP is accepted on a loopback host, for development and tests.
	schemeHTTP string = "http"
)

// parseAddress reads an absolute https URL, or an http one on a loopback host.
// field names the setting or the member it came from.
func parseAddress(field, raw string) (address *url.URL, err error) {
	parsed, perr := url.Parse(raw)
	//: url.Error quotes the text, which may hold credentials.
	if perr != nil || parsed.Host == "" || parsed.Opaque != "" {
		//: name the field only.
		return nil, configInvalid(field, "it is not an absolute URL")
	}
	//: credentials in an address end up in a log.
	if parsed.User != nil {
		//: name the field only.
		return nil, configInvalid(field, "it holds credentials")
	}
	//: a fragment never reaches the server (RFC 6749 §3.1, §3.1.2).
	if parsed.Fragment != "" || strings.Contains(raw, "#") {
		//: name the field only.
		return nil, configInvalid(field, "it has a fragment")
	}
	//: OpenID Connect Core §3.1.2.1 and §3.1.3.1 require TLS.
	if parsed.Scheme != schemeHTTPS && (parsed.Scheme != schemeHTTP || !isLoopback(parsed.Hostname())) {
		//: the one relaxation is a peer on this machine.
		return nil, errs.Wrap(coreoidc.InsecureEndpoint, errs.WrapParams{}, errs.String("field", field))
	}
	//: usable.
	return parsed, nil
}

// isLoopback reports whether host is this machine: a loopback address (RFC
// 8252 §7.3) or "localhost", which RFC 6761 §6.3 reserves for one. A name that
// merely begins with it, "localhost.example.com", is somebody else's.
func isLoopback(host string) bool {
	//: a reserved name.
	if strings.EqualFold(host, "localhost") {
		//: this machine.
		return true
	}
	address, err := netip.ParseAddr(host)
	//: 127.0.0.0/8 and ::1.
	return err == nil && address.IsLoopback()
}

// checkIssuer refuses an issuer that is not an identifier: OpenID Connect Core
// §2 gives it no query and no fragment.
func checkIssuer(issuer string) error {
	//: ConfigInvalid, InsecureEndpoint, or nil.
	return checkPlainAddress("Issuer", issuer)
}

// checkRedirectURL refuses a redirect URL a code should not travel to, or one
// that a callback cannot be held to: Flow.Finish compares paths, so two that
// differ by their query alone would be one.
func checkRedirectURL(redirect string) error {
	//: ConfigInvalid, InsecureEndpoint, or nil.
	return checkPlainAddress("RedirectURL", redirect)
}

// checkPlainAddress refuses what parseAddress refuses, and a query.
func checkPlainAddress(field, raw string) error {
	parsed, err := parseAddress(field, raw)
	//: ConfigInvalid or InsecureEndpoint.
	if err != nil {
		//: propagate.
		return err
	}
	//: a bare "?" is a query too.
	if parsed.RawQuery != "" || parsed.ForceQuery {
		//: name the field.
		return configInvalid(field, "it has a query")
	}
	//: scheme, host and path.
	return nil
}

// originOf renders the scheme, host and port that make u's origin (RFC 6454
// §4), the default port written out so two spellings compare equal.
func originOf(u *url.URL) string {
	port := u.Port()
	//: the port a scheme implies.
	if port == "" {
		port = "443"
		//: the only other scheme parseAddress accepts.
		if u.Scheme == schemeHTTP {
			port = "80"
		}
	}
	//: hosts are case-insensitive.
	return u.Scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
}

// allowedOrigins is the set of origins a discovery document may point at: the
// issuer's and those the configuration lists.
func allowedOrigins(issuer string, listed []string) (origins map[string]struct{}, err error) {
	origins = make(map[string]struct{}, len(listed)+1)
	own, ierr := parseAddress("Issuer", issuer)
	//: unreachable once the configuration was normalised; still typed.
	if ierr != nil {
		//: propagate.
		return nil, ierr
	}
	origins[originOf(own)] = struct{}{}
	//: each entry is an origin and nothing more.
	for _, entry := range listed {
		parsed, perr := parseAddress("EndpointOrigins", entry)
		//: ConfigInvalid or InsecureEndpoint.
		if perr != nil {
			//: propagate.
			return nil, perr
		}
		//: a path would look like a narrower permission than it is.
		if parsed.Path != "" && parsed.Path != "/" || parsed.RawQuery != "" {
			//: name the field.
			return nil, configInvalid("EndpointOrigins", "an entry has a path or a query")
		}
		origins[originOf(parsed)] = struct{}{}
	}
	//: complete.
	return origins, nil
}
