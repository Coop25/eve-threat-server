package web

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

// testTrustedProxies parses a comma-separated ETS_TRUSTED_PROXIES value with
// hostname lookups answered from hosts instead of DNS. A name missing from
// hosts does not resolve.
func testTrustedProxies(t *testing.T, value string, hosts map[string][]string) *TrustedProxies {
	t.Helper()
	trusted, err := ParseTrustedProxies(strings.Split(value, ","))
	if err != nil {
		t.Fatalf("ParseTrustedProxies(%q): %v", value, err)
	}
	trusted.lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		var addrs []netip.Addr
		for _, raw := range hosts[host] {
			addrs = append(addrs, netip.MustParseAddr(raw))
		}
		if len(addrs) == 0 {
			return nil, errors.New("no such host")
		}
		return addrs, nil
	}
	return trusted
}

func TestParseTrustedProxiesAcceptsRangesAddressesAndHostnames(t *testing.T) {
	trusted := testTrustedProxies(t, " 10.1.0.0/16 , 192.0.2.7,2001:db8::/32,::ffff:198.51.100.1, cloudflared,proxy.internal ,,", map[string][]string{
		"cloudflared":    {"172.18.0.5"},
		"proxy.internal": {"fd00::9"},
	})
	for _, addr := range []string{"10.1.200.3", "192.0.2.7", "2001:db8::1", "198.51.100.1", "::ffff:10.1.0.1", "172.18.0.5", "fd00::9"} {
		if !trusted.contains(netip.MustParseAddr(addr)) {
			t.Errorf("%s should be trusted", addr)
		}
	}
	for _, addr := range []string{"10.2.0.1", "192.0.2.8", "2001:db9::1", "172.18.0.1", "127.0.0.1"} {
		if trusted.contains(netip.MustParseAddr(addr)) {
			t.Errorf("%s should not be trusted", addr)
		}
	}
	if empty, err := ParseTrustedProxies(nil); err != nil || empty.contains(netip.MustParseAddr("127.0.0.1")) {
		t.Errorf("an empty list must trust nobody (err %v)", err)
	}
	var none *TrustedProxies
	if none.contains(netip.MustParseAddr("127.0.0.1")) {
		t.Error("a nil list must trust nobody")
	}
}

func TestParseTrustedProxiesRejectsInvalidEntries(t *testing.T) {
	for _, bad := range []string{"10.0.0.0/33", "10.0.0.300", "300", "not a host", "evil.example/24", "a..b"} {
		if _, err := ParseTrustedProxies([]string{bad}); err == nil {
			t.Errorf("ParseTrustedProxies(%q) succeeded, want an error", bad)
		}
	}
}

// cloudflared starts after the app and gets a new address whenever its
// container is recreated, so a hostname entry is looked up again rather than
// resolved once - but not on every request a spoofing client sends.
func TestTrustedProxyHostnamesResolveLazilyAndRefresh(t *testing.T) {
	var mu sync.Mutex
	current := map[string][]string{}
	lookups := 0
	now := time.Unix(1_700_000_000, 0)

	trusted, err := ParseTrustedProxies([]string{"cloudflared"})
	if err != nil {
		t.Fatal(err)
	}
	trusted.now = func() time.Time { return now }
	trusted.lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		mu.Lock()
		defer mu.Unlock()
		lookups++
		var addrs []netip.Addr
		for _, raw := range current[host] {
			addrs = append(addrs, netip.MustParseAddr(raw))
		}
		if len(addrs) == 0 {
			return nil, errors.New("no such host")
		}
		return addrs, nil
	}
	tunnel := netip.MustParseAddr("172.18.0.5")
	gateway := netip.MustParseAddr("172.18.0.1")

	// Lookup failure: not trusted.
	if trusted.contains(tunnel) {
		t.Fatal("trusted an address before the name resolved to it")
	}
	if lookups != 1 {
		t.Fatalf("lookups = %d, want 1 on first use", lookups)
	}
	for i := 0; i < 20; i++ {
		trusted.contains(gateway)
	}
	if lookups != 1 {
		t.Fatalf("lookups = %d after a burst of misses inside the refresh floor, want 1", lookups)
	}

	// Miss refresh: cloudflared comes up and the next miss after the floor finds it.
	current["cloudflared"] = []string{"172.18.0.5"}
	now = now.Add(trustedProxyMissRefresh)
	if !trusted.contains(tunnel) {
		t.Fatal("cloudflared not trusted once it resolves")
	}
	if trusted.contains(gateway) {
		t.Fatal("the gateway became trusted")
	}
	before := lookups
	for i := 0; i < 20; i++ {
		if !trusted.contains(tunnel) {
			t.Fatal("cloudflared stopped being trusted inside the TTL")
		}
	}
	if lookups != before {
		t.Fatalf("hits inside the TTL looked the name up again (%d -> %d)", before, lookups)
	}

	// TTL re-resolve: recreated on a new address.
	current["cloudflared"] = []string{"172.18.0.9"}
	now = now.Add(trustedProxyResolveTTL)
	if trusted.contains(tunnel) {
		t.Fatal("the old cloudflared address is still trusted after the TTL")
	}
	if !trusted.contains(netip.MustParseAddr("172.18.0.9")) {
		t.Fatal("the new cloudflared address is not trusted")
	}

	// Lookup failure later: the old address stops being trusted.
	delete(current, "cloudflared")
	now = now.Add(trustedProxyResolveTTL)
	if trusted.contains(netip.MustParseAddr("172.18.0.9")) {
		t.Fatal("address still trusted after the name stopped resolving")
	}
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
