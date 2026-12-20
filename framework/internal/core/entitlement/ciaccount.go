package entitlement

import "strings"

// CIProviderGitHub names GitHub Actions in a CIAccountValue.
const CIProviderGitHub string = "github"

// CIProviderGitLab names GitLab CI/CD in a CIAccountValue.
const CIProviderGitLab string = "gitlab"

// ciKeySeparator separates the parts of a CI account key.
const ciKeySeparator string = ":"

// Prefixes of the two account keys a roster's CI block may carry.
const (
	// githubKeyPrefix opens "github:<id>".
	githubKeyPrefix string = CIProviderGitHub + ciKeySeparator
	// gitlabKeyPrefix opens "gitlab:<host>:<id>".
	gitlabKeyPrefix string = CIProviderGitLab + ciKeySeparator
)

// Bounds on what an issuer and an id may spell.
const (
	// httpsScheme opens every issuer that may be listed.
	httpsScheme string = "https://"
	// httpsPort is the port https implies, left out of a host's name.
	httpsPort string = "443"
	// maxHostBytes is the longest DNS name.
	maxHostBytes int = 253
	// maxPort is the last TCP port.
	maxPort int = 65535
	// maxIDDigits holds any unsigned 64-bit id.
	maxIDDigits int = 20
	// decimalBase is the base ids and ports are written in.
	decimalBase int = 10
)

// hostLabelBytes are the bytes a label may hold.
const hostLabelBytes string = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-"

// CIAccountValue is the account a CI run was proven to belong to: the forge, the
// instance and the id the forge gave it.
//
// The three travel together because an id means nothing alone: two forges, and
// two GitLab instances, number their accounts independently.
type CIAccountValue struct {
	// Provider is CIProviderGitHub or CIProviderGitLab, and empty when no CI run
	// was proven.
	Provider string
	// Host is the forge's host: "github.com", or the GitLab instance's as
	// GitLabHost names it.
	Host string
	// ID is the account's immutable id: GitHub's repository_owner_id, or
	// GitLab's namespace_id. Never a path or a login, which can be renamed and
	// then claimed by somebody else.
	ID string
}

// Key returns the roster key of this account: "github:<id>" or
// "gitlab:<host>:<id>".
//
// It returns the empty string for an account that has no unambiguous key — an
// unknown provider, a missing part, an id that carries a separator, a GitLab id
// that is not a decimal number. CIEntitlementFor refuses the empty string.
func (a CIAccountValue) Key() string {
	//: Each forge spells its key, and an unknown one has none.
	switch a.Provider {
	//: One instance, so the id is the whole of it.
	case CIProviderGitHub:
		//: A separator would let an id spell another forge's key.
		if a.ID == "" || strings.Contains(a.ID, ciKeySeparator) {
			//: No unambiguous key.
			return ""
		}
		//: github:<id>.
		return githubKeyPrefix + a.ID
	//: Anyone can run an instance, so the host is part of the key.
	case CIProviderGitLab:
		host, usable := hostName(a.Host)
		//: The id being decimal is what makes the last colon the one that
		//: separates it, whatever port the host carries.
		if !usable || !isDecimal(a.ID, maxIDDigits) {
			//: No unambiguous key.
			return ""
		}
		//: gitlab:<host>:<id>.
		return gitlabKeyPrefix + host + ciKeySeparator + a.ID
	//: A forge this package does not know.
	default:
		//: No key.
		return ""
	}
}

// GitLabHost returns the host a GitLab issuer names, as an account key spells
// it, and whether the issuer can be used at all.
//
// The host is lower-cased and loses a default port; any other port stays, since
// it is another instance. Only "https://host[:port]" is usable: a path, a query,
// a fragment or userinfo is refused, because the host alone would then not say
// which instance it is.
func GitLabHost(issuer string) (host string, usable bool) {
	authority, secure := strings.CutPrefix(issuer, httpsScheme)
	//: Keys read in clear could be replaced on the way.
	if !secure {
		//: Not an issuer this package uses.
		return "", false
	}
	//: What follows the scheme must be a host and nothing else.
	return hostName(authority)
}

// hostName normalises "host[:port]", refusing anything else.
func hostName(authority string) (name string, usable bool) {
	host, port, hasPort := strings.Cut(authority, ciKeySeparator)
	//: The character set is what keeps out a path, a query, userinfo and an
	//: escape.
	if !isHost(host) {
		//: Not a host.
		return "", false
	}
	host = strings.ToLower(host)
	//: No port is https's own.
	if !hasPort {
		//: The bare host.
		return host, true
	}
	//: Also refuses a second colon, which would move the id in an account key.
	if !isPort(port) {
		//: Not a port.
		return "", false
	}
	//: https://h and https://h:443 are one instance.
	if port == httpsPort {
		//: The bare host.
		return host, true
	}
	//: Another port is another instance.
	return host + ciKeySeparator + port, true
}

// isHost reports whether host is a plain ASCII DNS name with no empty label.
func isHost(host string) bool {
	//: An empty or over-long name is not one.
	if host == "" || len(host) > maxHostBytes {
		//: Not a host.
		return false
	}
	//: Every label must be present: an empty one is a leading, trailing or
	//: doubled dot.
	for label := range strings.SplitSeq(host, ".") {
		//: One bad label refuses the name.
		if label == "" || strings.ContainsFunc(label, notHostRune) {
			//: Not a host.
			return false
		}
	}
	//: A host name.
	return true
}

// notHostRune reports whether r may not appear in a label.
func notHostRune(r rune) bool {
	//: ASCII letters, digits and the hyphen.
	return !strings.ContainsRune(hostLabelBytes, r)
}

// isPort reports whether port is a TCP port in its one decimal spelling.
func isPort(port string) bool {
	//: Five digits hold every port, so the sum below cannot overflow.
	if !isDecimal(port, len("65535")) {
		//: Not a port.
		return false
	}
	value := 0
	//: The digits are known to be digits.
	for _, digit := range []byte(port) {
		value = value*decimalBase + int(digit-'0')
	}
	//: Port 0 is refused by isDecimal's leading-zero rule.
	return value <= maxPort
}

// isDecimal reports whether text is a positive decimal number of at most
// maxDigits digits, in its one spelling: no sign and no leading zero.
func isDecimal(text string, maxDigits int) bool {
	//: A leading zero would give one number two spellings.
	if text == "" || len(text) > maxDigits || text[0] == '0' {
		//: Not a canonical number.
		return false
	}
	//: Digits only.
	return !strings.ContainsFunc(text, notDigit)
}

// notDigit reports whether r is not an ASCII digit.
func notDigit(r rune) bool {
	//: ASCII only: other scripts have digits too.
	return r < '0' || r > '9'
}
