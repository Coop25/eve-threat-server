package web

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// OAuth needs one or two requests to complete; more than a handful a minute
// from one address is automated (same numbers as MemeIndex).
const (
	authRatePerSecond = 0.5
	authRateBurst     = 10.0

	limiterIdleTTL    = 15 * time.Minute
	limiterMaxBuckets = 100000
)

// rateLimiter is a set of refilling token buckets keyed by client address.
type rateLimiter struct {
	mu        sync.Mutex
	buckets   map[string]*rateBucket
	lastSweep time.Time
}

type rateBucket struct {
	tokens   float64
	lastSeen time.Time
}

func newRateLimiter() *rateLimiter { return &rateLimiter{buckets: map[string]*rateBucket{}} }

func (rl *rateLimiter) allow(key string) bool {
	now := time.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()
	// Amortised sweep of idle buckets keeps memory bounded without a goroutine.
	if now.Sub(rl.lastSweep) > time.Minute || len(rl.buckets) > limiterMaxBuckets {
		for k, b := range rl.buckets {
			if now.Sub(b.lastSeen) > limiterIdleTTL {
				delete(rl.buckets, k)
			}
		}
		rl.lastSweep = now
	}
	b := rl.buckets[key]
	if b == nil {
		rl.buckets[key] = &rateBucket{tokens: authRateBurst - 1, lastSeen: now}
		return true
	}
	b.tokens = min(authRateBurst, b.tokens+now.Sub(b.lastSeen).Seconds()*authRatePerSecond)
	b.lastSeen = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// clientIP is the caller's address for abuse controls. The forwarding header
// (CF-Connecting-IP unless configured) is believed only when the connection
// comes from a trusted proxy; anyone else could pick their own bucket. For a
// comma-separated list (X-Forwarded-For) the right-most entry that is not
// itself a trusted proxy is the client: entries further left are whatever the
// client chose to send.
func (a *authService) clientIP(r *http.Request) string {
	peer := strings.TrimSpace(r.RemoteAddr)
	if host, _, err := net.SplitHostPort(peer); err == nil {
		peer = host
	}
	if isLocal(r) {
		return peer // a direct connection: no proxy header is believed
	}
	header := a.cfg.ClientIPHeader
	if header == "" {
		header = "CF-Connecting-IP"
	}
	if len(a.cfg.TrustedProxies) == 0 || !a.trusted(peer) {
		return peer
	}
	values := strings.Split(strings.Join(r.Header.Values(header), ","), ",")
	for i := len(values) - 1; i >= 0; i-- {
		v := strings.TrimSpace(values[i])
		if v == "" {
			continue
		}
		addr, err := netip.ParseAddr(v)
		if err != nil {
			return peer // unparseable: do not guess
		}
		if !a.trusted(addr.String()) {
			return addr.Unmap().String()
		}
	}
	return peer
}

func (a *authService) trusted(ip string) bool {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range a.cfg.TrustedProxies {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// limiterKey buckets IPv6 clients by /64 (one subscriber typically owns a
// whole /64, so per-address buckets would be free to rotate). IPv4 and
// IPv4-mapped addresses key as plain IPv4.
func limiterKey(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	addr = addr.Unmap()
	if addr.Is6() {
		if p, err := addr.Prefix(64); err == nil {
			return p.String()
		}
	}
	return addr.String()
}

// rateLimitByIP throttles a pre-auth handler per client IP.
func (s *Server) rateLimitByIP(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.limiter.allow(limiterKey(s.auth.clientIP(r))) {
			w.Header().Set("Retry-After", "60")
			writeError(w, http.StatusTooManyRequests, "too many requests; slow down and try again shortly")
			return
		}
		next(w, r)
	})
}
