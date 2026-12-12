package web

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/Coop25/eve-threat-server/internal/trustedproxy"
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
		TrustedProxies: testTrustedProxies(t, "172.30.0.2/32,10.0.0.0/8", nil),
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

// testTrustedProxies parses a comma-separated trusted-proxy list with hostname
// lookups answered from hosts instead of DNS.
func testTrustedProxies(t *testing.T, value string, hosts map[string][]string) *trustedproxy.Set {
	t.Helper()
	set, err := trustedproxy.Parse(strings.Split(value, ","))
	if err != nil {
		t.Fatal(err)
	}
	set.SetLookup(func(_ context.Context, host string) ([]netip.Addr, error) {
		var addrs []netip.Addr
		for _, raw := range hosts[host] {
			addrs = append(addrs, netip.MustParseAddr(raw))
		}
		if len(addrs) == 0 {
			return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
		}
		return addrs, nil
	})
	return set
}

func TestClientIPWithNamedProxy(t *testing.T) {
	a := &authService{cfg: AuthConfig{
		TrustedProxies: testTrustedProxies(t, "127.0.0.0/8,::1/128,cloudflared", map[string][]string{"cloudflared": {"172.20.0.4"}}),
	}}
	cf := func(peer, ip string) string {
		return a.clientIP(reqFrom(peer, map[string]string{"CF-Connecting-IP": ip}))
	}
	// Blank ClientIPHeader means CF-Connecting-IP.
	k1 := limiterKey(cf("172.20.0.4:5000", "198.51.100.7"))
	k2 := limiterKey(cf("172.20.0.4:5000", "198.51.100.8"))
	if k1 == k2 || k1 != "198.51.100.7" {
		t.Fatalf("tunnel visitors share a bucket: %q %q", k1, k2)
	}
	// Untrusted peer (e.g. the Docker gateway) with a forged header is keyed by the peer.
	if got := cf("172.20.0.1:5000", "198.51.100.7"); got != "172.20.0.1" {
		t.Fatalf("untrusted peer clientIP = %q, want the peer", got)
	}
}
