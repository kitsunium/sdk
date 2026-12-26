package server_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	corenet "github.com/kitsunium/sdk/internal/core/net"
	"github.com/kitsunium/sdk/internal/kernel/errs"
	"github.com/kitsunium/sdk/internal/service/net/server"
)

// fakeLimiter records the keys it is asked about and refuses after n.
type fakeLimiter struct {
	allow int
	keys  []string
}

func (f *fakeLimiter) Allow(key []byte, _ int64) (bool, int) {
	f.keys = append(f.keys, string(key))
	if len(f.keys) > f.allow {
		return false, 7
	}
	return true, 0
}

func TestRateLimit_netHTTP(t *testing.T) {
	l := &fakeLimiter{allow: 1}
	mw, err := server.RateLimit(l, server.RateKeyRemoteAddr())
	if err != nil {
		t.Fatal(err)
	}
	reached := 0
	h := mw(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached++ }))
	do := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = "203.0.113.7:51234"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := do(); reached != 1 || w.Code != 200 {
		t.Fatalf("first: %d %d", reached, w.Code)
	}
	w := do()
	if reached != 1 || w.Code != 429 || w.Header().Get("Retry-After") != "7" || w.Header().Get("Connection") != "close" {
		t.Fatalf("second: reached %d, %d, %v", reached, w.Code, w.Header())
	}
	if l.keys[0] != "203.0.113.7" {
		t.Fatalf("keyed on %q: the port would give a client a bucket per connection", l.keys[0])
	}
}

func TestRateLimit_header(t *testing.T) {
	l := &fakeLimiter{allow: 5}
	mw, err := server.RateLimit(l, server.RateKeyHeader("x-api-key"))
	if err != nil {
		t.Fatal(err)
	}
	h := mw(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-Api-Key", "k1")
	h.ServeHTTP(httptest.NewRecorder(), r)
	if l.keys[0] != "k1" {
		t.Fatalf("%q", l.keys[0])
	}
}

func TestRateLimit_refusals(t *testing.T) {
	if _, err := server.RateLimit(nil, server.RateKeyRemoteAddr()); !errs.HasCode(err, corenet.CodeHTTP1Misconfigured) {
		t.Errorf("nil limiter: %v", err)
	}
	if _, err := server.RateLimit(&fakeLimiter{}, server.HTTPRateKeyValue{}); !errs.HasCode(err, corenet.CodeHTTP1Misconfigured) {
		t.Errorf("zero key: %v", err)
	}
}

// TestRateLimit_remoteAddrKey pins what a peer is charged as: an IPv6 peer by
// its /64, an IPv4 one by its address, and a text that names no address by
// itself.
func TestRateLimit_remoteAddrKey(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, remote, key string }{
		{"ipv4", "203.0.113.7:51234", "203.0.113.7"},
		{"ipv4 without a port", "203.0.113.7", "203.0.113.7"},
		{"ipv4 written in ipv6", "[::ffff:203.0.113.7]:51234", "203.0.113.7"},
		{"ipv6", "[2001:db8:1:2::1]:51234", "2001:db8:1:2::/64"},
		{"ipv6 same /64", "[2001:db8:1:2:ffff:ffff:ffff:ffff]:443", "2001:db8:1:2::/64"},
		{"ipv6 next /64", "[2001:db8:1:3::1]:51234", "2001:db8:1:3::/64"},
		{"ipv6 with a zone", "[fe80::1%eth0]:51234", "fe80::/64"},
		{"ipv6 without a port", "2001:db8:1:2::9", "2001:db8:1:2::/64"},
		{"not an address", "peer-7:51234", "peer-7"},
		{"not an address, with colons", "pipe:a:b", "pipe:a:b"},
		{"unix socket", "@", "@"},
		{"empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			l := &fakeLimiter{allow: 1}
			mw, err := server.RateLimit(l, server.RateKeyRemoteAddr())
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = tc.remote
			mw(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(httptest.NewRecorder(), r)
			if len(l.keys) != 1 || l.keys[0] != tc.key {
				t.Fatalf("%q keyed on %q, want %q", tc.remote, l.keys, tc.key)
			}
		})
	}
}
