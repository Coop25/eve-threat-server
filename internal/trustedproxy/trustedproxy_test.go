package trustedproxy

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

// testSet parses a comma-separated ETS_TRUSTED_PROXIES value with
// hostname lookups answered from hosts instead of DNS. A name missing from
// hosts does not resolve.
func notFound() error { return &net.DNSError{Err: "no such host", IsNotFound: true} }

func testSet(t *testing.T, value string, hosts map[string][]string) *Set {
	t.Helper()
	trusted, err := Parse(strings.Split(value, ","))
	if err != nil {
		t.Fatalf("Parse(%q): %v", value, err)
	}
	trusted.lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		var addrs []netip.Addr
		for _, raw := range hosts[host] {
			addrs = append(addrs, netip.MustParseAddr(raw))
		}
		if len(addrs) == 0 {
			return nil, notFound()
		}
		return addrs, nil
	}
	return trusted
}

func TestParseAcceptsRangesAddressesAndHostnames(t *testing.T) {
	trusted := testSet(t, " 10.1.0.0/16 , 192.0.2.7,2001:db8::/32,::ffff:198.51.100.1, cloudflared,proxy.internal ,,", map[string][]string{
		"cloudflared":    {"172.18.0.5"},
		"proxy.internal": {"fd00::9"},
	})
	for _, addr := range []string{"10.1.200.3", "192.0.2.7", "2001:db8::1", "198.51.100.1", "::ffff:10.1.0.1", "172.18.0.5", "fd00::9"} {
		if !trusted.Contains(netip.MustParseAddr(addr)) {
			t.Errorf("%s should be trusted", addr)
		}
	}
	for _, addr := range []string{"10.2.0.1", "192.0.2.8", "2001:db9::1", "172.18.0.1", "127.0.0.1"} {
		if trusted.Contains(netip.MustParseAddr(addr)) {
			t.Errorf("%s should not be trusted", addr)
		}
	}
	if empty, err := Parse(nil); err != nil || empty.Contains(netip.MustParseAddr("127.0.0.1")) {
		t.Errorf("an empty list must trust nobody (err %v)", err)
	}
	var none *Set
	if none.Contains(netip.MustParseAddr("127.0.0.1")) {
		t.Error("a nil list must trust nobody")
	}
}

func TestParseRejectsInvalidEntries(t *testing.T) {
	for _, bad := range []string{"10.0.0.0/33", "10.0.0.300", "300", "not a host", "evil.example/24", "a..b"} {
		if _, err := Parse([]string{bad}); err == nil {
			t.Errorf("Parse(%q) succeeded, want an error", bad)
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

	trusted, err := Parse([]string{"cloudflared"})
	if err != nil {
		t.Fatal(err)
	}
	trusted.async = func(f func()) { f() } // run refreshes inline, deterministically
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
			return nil, notFound()
		}
		return addrs, nil
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return lookups }
	tunnel := netip.MustParseAddr("172.18.0.5")
	gateway := netip.MustParseAddr("172.18.0.1")

	// Lookup failure: not trusted.
	if trusted.Contains(tunnel) {
		t.Fatal("trusted an address before the name resolved to it")
	}
	if count() != 1 {
		t.Fatalf("lookups = %d, want 1 on first use", count())
	}
	for i := 0; i < 20; i++ {
		trusted.Contains(gateway)
	}
	if count() != 1 {
		t.Fatalf("lookups = %d after a burst of misses inside the refresh floor, want 1", count())
	}

	// Miss refresh: cloudflared comes up. The first miss after the floor
	// answers from the cache (still untrusted) and refreshes behind it.
	current["cloudflared"] = []string{"172.18.0.5"}
	now = now.Add(trustedProxyMissRefresh)
	if trusted.Contains(tunnel) {
		t.Fatal("the stale answer should still be untrusted")
	}
	if !trusted.Contains(tunnel) {
		t.Fatal("cloudflared not trusted once the refresh finished")
	}
	if trusted.Contains(gateway) {
		t.Fatal("the gateway became trusted")
	}
	before := count()
	for i := 0; i < 20; i++ {
		if !trusted.Contains(tunnel) {
			t.Fatal("cloudflared stopped being trusted inside the TTL")
		}
	}
	if count() != before {
		t.Fatalf("hits inside the TTL looked the name up again (%d -> %d)", before, count())
	}

	// TTL expiry: recreated on a new address. The expired request is served
	// stale (old address still trusted) while the refresh runs.
	current["cloudflared"] = []string{"172.18.0.9"}
	now = now.Add(trustedProxyResolveTTL)
	if !trusted.Contains(tunnel) {
		t.Fatal("the expired entry should be served stale, not blocked on DNS")
	}
	if trusted.Contains(tunnel) {
		t.Fatal("the old cloudflared address is still trusted after the refresh")
	}
	if !trusted.Contains(netip.MustParseAddr("172.18.0.9")) {
		t.Fatal("the new cloudflared address is not trusted")
	}

	// Definitive not-found drops trust at the next refresh.
	delete(current, "cloudflared")
	now = now.Add(trustedProxyResolveTTL)
	trusted.Contains(netip.MustParseAddr("172.18.0.9"))
	if trusted.Contains(netip.MustParseAddr("172.18.0.9")) {
		t.Fatal("address still trusted after the name stopped existing")
	}
}

func TestTransientLookupErrorKeepsLastGoodAddresses(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	var mu sync.Mutex
	var lookupErr error
	trusted, _ := Parse([]string{"cloudflared"})
	trusted.async = func(f func()) { f() }
	trusted.now = func() time.Time { return now }
	trusted.lookup = func(context.Context, string) ([]netip.Addr, error) {
		mu.Lock()
		defer mu.Unlock()
		if lookupErr != nil {
			return nil, lookupErr
		}
		return []netip.Addr{netip.MustParseAddr("172.18.0.5")}, nil
	}
	tunnel := netip.MustParseAddr("172.18.0.5")
	if !trusted.Contains(tunnel) {
		t.Fatal("not trusted after the first lookup")
	}
	mu.Lock()
	lookupErr = &net.DNSError{Err: "server misbehaving", IsTemporary: true}
	mu.Unlock()
	for i := 0; i < 3; i++ {
		now = now.Add(trustedProxyResolveTTL)
		trusted.Contains(tunnel) // triggers a refresh that fails
		if !trusted.Contains(tunnel) {
			t.Fatalf("round %d: a transient DNS error dropped trust", i)
		}
	}
	mu.Lock()
	lookupErr = errors.New("i/o timeout")
	mu.Unlock()
	now = now.Add(trustedProxyResolveTTL)
	trusted.Contains(tunnel)
	if !trusted.Contains(tunnel) {
		t.Fatal("a plain timeout dropped trust")
	}
	mu.Lock()
	lookupErr = notFound()
	mu.Unlock()
	now = now.Add(trustedProxyResolveTTL)
	trusted.Contains(tunnel)
	if trusted.Contains(tunnel) {
		t.Fatal("NXDOMAIN kept trust")
	}
}

func TestEachHostGetsItsOwnLookupTimeout(t *testing.T) {
	trusted, _ := Parse([]string{"a.internal", "b.internal"})
	var deadlines []time.Time
	trusted.lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
		d, ok := ctx.Deadline()
		if !ok {
			t.Error("lookup context has no deadline")
		}
		deadlines = append(deadlines, d)
		time.Sleep(20 * time.Millisecond)
		return nil, notFound()
	}
	trusted.Contains(netip.MustParseAddr("172.18.0.5"))
	if len(deadlines) != 2 || !deadlines[1].After(deadlines[0].Add(10*time.Millisecond)) {
		t.Fatalf("hosts share one deadline: %v", deadlines)
	}
}

func TestConcurrentFirstLookupIsSingleFlight(t *testing.T) {
	var mu sync.Mutex
	lookups := 0
	release := make(chan struct{})
	trusted, _ := Parse([]string{"cloudflared"})
	trusted.lookup = func(context.Context, string) ([]netip.Addr, error) {
		mu.Lock()
		lookups++
		mu.Unlock()
		<-release
		return []netip.Addr{netip.MustParseAddr("172.18.0.5")}, nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			trusted.Contains(netip.MustParseAddr("172.18.0.5"))
		}()
	}
	time.Sleep(100 * time.Millisecond) // let the losers pass the CAS while the lookup is held
	close(release)
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if lookups != 1 {
		t.Fatalf("lookups = %d, want exactly 1", lookups)
	}
}

// 0.0.0.0/32 is the documented way to trust nobody under compose, where a
// blank value falls back to the default.
func TestZeroAddressEntryTrustsNobody(t *testing.T) {
	trusted, err := Parse([]string{"0.0.0.0/32"})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"127.0.0.1", "10.0.0.1", "172.18.0.5", "::1", "203.0.113.9"} {
		if trusted.Contains(netip.MustParseAddr(a)) {
			t.Errorf("%s trusted by 0.0.0.0/32", a)
		}
	}
}
