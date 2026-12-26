package server

import (
	stdnet "net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	corenet "github.com/kitsunium/sdk/internal/core/net"
	"github.com/kitsunium/sdk/internal/kernel/clock"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

// The kinds of key RateLimit may read.
const (
	// httpRateKeyNone is the zero HTTPRateKeyValue, refused.
	httpRateKeyNone uint8 = iota
	// httpRateKeyRemote keys on the peer address.
	httpRateKeyRemote
	// httpRateKeyHeader keys on a request field.
	httpRateKeyHeader
)

const (
	// rateKeyPrefixBits is the IPv6 prefix that names one peer.
	rateKeyPrefixBits int = 64
	// rateKeyAddrSize holds the longest key an IPv6 address is folded to.
	rateKeyAddrSize int = len("ffff:ffff:ffff:ffff::/64")
)

// HTTPRateKeyValue is what RateLimit keys a request on, built by RateKeyRemoteAddr or
// RateKeyHeader; the zero HTTPRateKeyValue is refused.
type HTTPRateKeyValue struct {
	// kind is the kind of key, zero for none.
	kind uint8
	// header is the field name, canonicalized.
	header string
}

// RateKeyRemoteAddr keys a request on its peer address, without the port: an IPv4
// address itself, written in IPv6 or not, and the /64 of an IPv6 one, without its
// zone, since one IPv6 peer usually holds a whole /64. A text that is not an
// address is the key as it is. Behind a proxy the peer is the proxy: then
// RateKeyHeader, on a field the proxy sets.
func RateKeyRemoteAddr() HTTPRateKeyValue {
	//: a key on the socket's peer.
	return HTTPRateKeyValue{kind: httpRateKeyRemote}
}

// RateKeyHeader keys a request on its first field name, canonicalized. A field is
// only as trustworthy as whatever sets it in front of this server.
func RateKeyHeader(name string) HTTPRateKeyValue {
	//: a key on a field.
	return HTTPRateKeyValue{kind: httpRateKeyHeader, header: http.CanonicalHeaderKey(name)}
}

// RateLimit returns the rate-limit middleware of a net/http group, the port the
// http1 chain's link calls: a request over its key's budget is answered 429 with
// Retry-After and Connection: close. key says what a request is keyed on:
// RateKeyRemoteAddr, or RateKeyHeader for a value a trusted proxy sets. A nil
// limiter or a zero key is refused with corenet.HTTP1Misconfigured.
func RateLimit(l corenet.HTTP1Limiter, key HTTPRateKeyValue) (corenet.Middleware[http.Handler], error) {
	//: a middleware that limits by nothing.
	if l == nil {
		//: refused.
		return nil, rateMisconfigured("limiter")
	}
	//: a key the middleware cannot read.
	if key.kind == httpRateKeyNone || (key.kind == httpRateKeyHeader && key.header == "") {
		//: refused.
		return nil, rateMisconfigured("key")
	}
	//: the limiter's clock: a monotonic count from here.
	epoch := clock.System.Now()
	//: the middleware wraps each handler it is given.
	return func(next http.Handler) http.Handler {
		//: read per request here: net/http has no batch to share a stamp over.
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			now := clock.System.Now().Sub(epoch).Nanoseconds()
			ok, after := l.Allow(rateKeyOf(r, key), now)
			//: over budget: refused, and no handler runs.
			if !ok {
				w.Header().Set("Retry-After", strconv.Itoa(after))
				w.Header().Set("Connection", "close")
				w.WriteHeader(http.StatusTooManyRequests)
				//: refused.
				return
			}
			next.ServeHTTP(w, r)
		})
	}, nil
}

// rateKeyOf reads the bytes key names off r.
func rateKeyOf(r *http.Request, key HTTPRateKeyValue) []byte {
	//: a field's value.
	if key.kind == httpRateKeyHeader {
		//: the value, absent or not.
		return []byte(r.Header.Get(key.header))
	}
	host, _, err := stdnet.SplitHostPort(r.RemoteAddr)
	//: a transport that gives no port (a unix socket, a test).
	if err != nil {
		//: the whole address.
		return addressKey(r.RemoteAddr)
	}
	//: the address alone, so the same client keeps one bucket across connections.
	return addressKey(host)
}

// addressKey returns the bytes a peer at address is keyed on.
func addressKey(address string) []byte {
	//: only an IPv6 address has a colon: IPv4 is its own key, never parsed.
	if !strings.Contains(address, ":") {
		//: as it is.
		return []byte(address)
	}
	ip, err := netip.ParseAddr(address)
	//: not an address.
	if err != nil {
		//: names itself.
		return []byte(address)
	}
	ip = ip.Unmap()
	//: an IPv4 address written in IPv6.
	if ip.Is4() {
		//: the key of the address itself.
		return ip.AppendTo(make([]byte, 0, rateKeyAddrSize))
	}
	//: the /64, which PrefixFrom takes without the zone.
	return netip.PrefixFrom(ip, rateKeyPrefixBits).Masked().AppendTo(make([]byte, 0, rateKeyAddrSize))
}

// rateMisconfigured names what the middleware refused.
func rateMisconfigured(what string) error {
	//: once, at construction.
	return errs.Wrap(corenet.HTTP1Misconfigured, errs.WrapParams{}, errs.String("link", "RateLimit"), errs.String("option", what))
}
