package web

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func reqFrom(peer string, headers map[string]string) *http.Request {
	r := httptest.NewRequest("GET", "/auth/login", nil)
	r.RemoteAddr = peer
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	return r
}

func TestClientIPHeaderHandling(t *testing.T) {
	a := &authService{cfg: AuthConfig{
		ClientIPHeader: "X-Forwarded-For",
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("172.30.0.2/32"), netip.MustParsePrefix("10.0.0.0/8")},
	}}
	cases := []struct {
		name, peer, xff, want string
	}{
		{"untrusted peer ignores header", "203.0.113.9:1234", "198.51.100.7", "203.0.113.9"},
		{"trusted peer, single value", "172.30.0.2:5000", "198.51.100.7", "198.51.100.7"},
		{"client-supplied left entries are ignored", "172.30.0.2:5000", "1.2.3.4, 198.51.100.7", "198.51.100.7"},
		{"trusted hops are skipped", "172.30.0.2:5000", "198.51.100.7, 10.1.1.1", "198.51.100.7"},
		{"all trusted falls back to peer", "172.30.0.2:5000", "10.1.1.1", "172.30.0.2"},
		{"garbage falls back to peer", "172.30.0.2:5000", "not-an-ip", "172.30.0.2"},
		{"no header", "172.30.0.2:5000", "", "172.30.0.2"},
	}
	for _, tc := range cases {
		h := map[string]string{}
		if tc.xff != "" {
			h["X-Forwarded-For"] = tc.xff
		}
		if got := a.clientIP(reqFrom(tc.peer, h)); got != tc.want {
			t.Errorf("%s: clientIP = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestLimiterKeyBucketsIPv6By64(t *testing.T) {
	if a, b := limiterKey("2001:db8:1:2::1"), limiterKey("2001:db8:1:2:ffff::9"); a != b {
		t.Fatalf("same /64 got different keys %q %q", a, b)
	}
	if a, b := limiterKey("2001:db8:1:2::1"), limiterKey("2001:db8:1:3::1"); a == b {
		t.Fatalf("different /64s share key %q", a)
	}
	if got := limiterKey("198.51.100.7"); got != "198.51.100.7" {
		t.Fatalf("ipv4 key = %q", got)
	}
	// An IPv4-mapped address keys like the plain IPv4 one.
	if got := limiterKey("::ffff:198.51.100.7"); got != "198.51.100.7" {
		t.Fatalf("mapped key = %q", got)
	}
}
