// Package trustedproxy is the set of reverse-proxy peers (ETS_TRUSTED_PROXIES)
// whose forwarded client-IP header is believed. It imports no project
// packages so config and web can both use it.
package trustedproxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The default for ETS_TRUSTED_PROXIES (see internal/config) is loopback plus
// the cloudflared service from the bundled compose file, found by name.
// cloudflared reaches the app over the compose network, so the app sees that
// container's own address. Trusting a whole private range instead would also
// trust the Docker gateway, where a connection to a published port appears to
// come from, letting direct visitors pick their own rate-limit bucket.

const (
	// Hostname entries are re-resolved this often while they keep matching,
	// so a recreated cloudflared container is picked up on its new address.
	trustedProxyResolveTTL = 30 * time.Second
	// A peer that matches nothing triggers an early re-resolve, at most this
	// often, so a tunnel that starts after the app (compose waits for the app
	// to be healthy first) is trusted within seconds rather than a full TTL.
	// The floor stops direct clients sending a forged header from turning
	// every request into a DNS lookup.
	trustedProxyMissRefresh = 5 * time.Second
	// Bounds the one request that waits on a lookup.
	trustedProxyLookupTimeout = 2 * time.Second
)

// trustedProxyHostname matches a DNS name or compose service name. Underscores
// are allowed because compose service names may contain them.
var trustedProxyHostname = regexp.MustCompile(`^[A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?(\.[A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?)*\.?$`)

// Set is the set of peers whose forwarded client-IP header is believed. Entries are CIDR ranges, bare
// addresses, or hostnames. Hostnames are resolved lazily and cached, because
// the proxy they name (cloudflared in compose) may start after the app and
// get a new address whenever its container is recreated. A nil set trusts
// nobody.
type Set struct {
	prefixes []netip.Prefix
	hosts    []string

	lookup func(ctx context.Context, host string) ([]netip.Addr, error) // overridable in tests
	now    func() time.Time                                             // overridable in tests
	// async runs a background refresh; tests run it inline.
	async func(func())

	mu         sync.Mutex
	resolved   map[string][]netip.Addr // last good addresses per host
	resolvedAt time.Time
	done       bool // an initial lookup has completed
	refreshing atomic.Bool
}

// SetLookup replaces the DNS lookup, for tests in other packages.
func (t *Set) SetLookup(f func(ctx context.Context, host string) ([]netip.Addr, error)) {
	t.lookup = f
}

// Parse builds the set from ETS_TRUSTED_PROXIES entries,
// rejecting anything that is not a CIDR range, an address or a hostname so a
// typo fails at startup instead of silently trusting nothing.
func Parse(entries []string) (*Set, error) {
	t := &Set{
		lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		},
		now:      time.Now,
		async:    func(f func()) { go f() },
		resolved: map[string][]netip.Addr{},
	}
	for _, raw := range entries {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		if prefix, err := netip.ParsePrefix(entry); err == nil {
			t.prefixes = append(t.prefixes, prefix.Masked())
			continue
		}
		if addr, err := netip.ParseAddr(entry); err == nil {
			addr = addr.Unmap().WithZone("")
			t.prefixes = append(t.prefixes, netip.PrefixFrom(addr, addr.BitLen()))
			continue
		}
		if validTrustedProxyHostname(entry) {
			t.hosts = append(t.hosts, strings.TrimSuffix(entry, "."))
			continue
		}
		return nil, fmt.Errorf("%q is not a CIDR range, IP address or hostname", entry)
	}
	return t, nil
}

// validTrustedProxyHostname accepts a DNS name, but not one whose last label
// is all digits: that is a mistyped address such as 10.0.0.300, which would
// otherwise be looked up as a name and quietly trust nothing.
func validTrustedProxyHostname(entry string) bool {
	if len(entry) > 253 || !trustedProxyHostname.MatchString(entry) {
		return false
	}
	labels := strings.Split(strings.TrimSuffix(entry, "."), ".")
	return strings.Trim(labels[len(labels)-1], "0123456789") != ""
}

// Contains reports whether addr is one of the trusted proxies.
func (t *Set) Contains(addr netip.Addr) bool {
	if t == nil || !addr.IsValid() {
		return false
	}
	addr = addr.Unmap().WithZone("")
	for _, prefix := range t.prefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	if len(t.hosts) == 0 {
		return false
	}

	hit, age, done := t.matchResolved(addr)
	if !done {
		// First lookup: nothing cached, so this one request waits on DNS.
		// Requests that lose the CAS meanwhile fail closed (not trusted)
		// rather than queueing behind it.
		if !t.refreshing.CompareAndSwap(false, true) {
			return false
		}
		defer t.refreshing.Store(false)
		t.resolve()
		hit, _, _ = t.matchResolved(addr)
		return hit
	}
	if hit && age < trustedProxyResolveTTL {
		return true
	}
	if !hit && age < trustedProxyMissRefresh {
		return false
	}
	// Stale: answer from the cache and refresh in the background, one
	// refresh at a time, so no request waits on DNS.
	if t.refreshing.CompareAndSwap(false, true) {
		t.async(func() {
			defer t.refreshing.Store(false)
			t.resolve()
		})
	}
	return hit
}

// matchResolved checks addr against the last resolution of the hostname
// entries, and reports how old it is and whether one has completed.
func (t *Set) matchResolved(addr netip.Addr) (hit bool, age time.Duration, done bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	age = t.now().Sub(t.resolvedAt)
	for _, addrs := range t.resolved {
		for _, candidate := range addrs {
			if candidate == addr {
				return true, age, t.done
			}
		}
	}
	return false, age, t.done
}

// resolve looks every hostname entry up again, each with its own timeout. A
// definitive "no such host" (the tunnel is not running) drops that host's
// addresses at once; any other error (timeout, SERVFAIL, network) keeps the
// last good ones until a lookup succeeds.
func (t *Set) resolve() {
	next := map[string][]netip.Addr{}
	t.mu.Lock()
	for h, a := range t.resolved {
		next[h] = a
	}
	t.mu.Unlock()
	for _, host := range t.hosts {
		ctx, cancel := context.WithTimeout(context.Background(), trustedProxyLookupTimeout)
		addrs, err := t.lookup(ctx, host)
		cancel()
		if err != nil {
			var dnsErr *net.DNSError
			if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
				delete(next, host)
			}
			continue
		}
		var clean []netip.Addr
		for _, addr := range addrs {
			clean = append(clean, addr.Unmap().WithZone(""))
		}
		next[host] = clean
	}
	t.mu.Lock()
	t.resolved = next
	t.resolvedAt = t.now()
	t.done = true
	t.mu.Unlock()
}
