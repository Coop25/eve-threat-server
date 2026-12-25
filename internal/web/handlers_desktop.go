package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Coop25/eve-threat-server/internal/store"
)

// The request body may be twice the scan's byte limit (Deps.ScanLimits), for
// JSON escaping.
const (
	// maxCharacterLen caps the scanner character name.
	maxCharacterLen = 64
	// maxClientLen caps the logged client string.
	maxClientLen = 64

	desktopRate  = 1.0 // scans per second per token
	desktopBurst = 5.0

	tokenBucketIdle = time.Minute // a bucket idle this long is full again
	tokenBucketMax  = 10000
)

// TokenStore is the slice of the store the token routes and the desktop
// endpoint need.
type TokenStore interface {
	CreateToken(ctx context.Context, userID, name string, p store.TokenPerms) (string, store.Token, error)
	ListTokens(ctx context.Context, userID string) ([]store.Token, error)
	RevokeToken(ctx context.Context, tokenID, actorUserID string, actorIsAdmin bool) error
	UserForToken(ctx context.Context, plain string) (store.TokenAuth, error)
}

// tokenLimiter is a bounded set of per-token buckets kept in memory.
type tokenLimiter struct {
	rate, burst float64 // requests per second, and at once

	mu      sync.Mutex
	buckets map[string]*rateBucket
}

func newTokenLimiter(rate, burst float64) *tokenLimiter {
	return &tokenLimiter{rate: rate, burst: burst, buckets: map[string]*rateBucket{}}
}

// allow takes a token from the bucket; when empty it reports how long until
// the next one.
func (l *tokenLimiter) allow(key string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buckets[key]
	if b == nil {
		if len(l.buckets) >= tokenBucketMax {
			l.evictLocked(now)
		}
		l.buckets[key] = &rateBucket{tokens: l.burst - 1, lastSeen: now}
		return true, 0
	}
	b.tokens = min(l.burst, b.tokens+max(0, now.Sub(b.lastSeen).Seconds())*l.rate)
	b.lastSeen = now
	if b.tokens < 1 {
		return false, time.Duration((1 - b.tokens) / l.rate * float64(time.Second))
	}
	b.tokens--
	return true, 0
}

// evictLocked drops idle buckets (a refilled bucket equals a new one); if
// every bucket is active it drops an arbitrary one so the map stays bounded.
func (l *tokenLimiter) evictLocked(now time.Time) {
	for k, b := range l.buckets {
		if now.Sub(b.lastSeen) > tokenBucketIdle {
			delete(l.buckets, k)
		}
	}
	for k := range l.buckets {
		if len(l.buckets) < tokenBucketMax {
			break
		}
		delete(l.buckets, k)
	}
}

func bearerToken(r *http.Request) string {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(h) < 7 || !strings.EqualFold(h[:7], "bearer ") {
		return ""
	}
	return strings.TrimSpace(h[7:])
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// tokenUse is what a bearer-token request wants to do.
type tokenUse int

const (
	useScan      tokenUse = iota // send scans
	useReadKills                 // read kill activity
)

// bearerAuth checks that the request's bearer token, and the account that owns
// it, may do use. When not (or when that cannot be checked) it writes the
// 401, 403 or 503 itself and returns false.
func (s *Server) bearerAuth(w http.ResponseWriter, r *http.Request, use tokenUse) (store.TokenAuth, bool) {
	refuse := func(status int, msg string) (store.TokenAuth, bool) {
		if status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", "Bearer")
		}
		if status == http.StatusServiceUnavailable {
			writeUnavailable(w, msg)
		} else {
			writeError(w, status, msg)
		}
		return store.TokenAuth{}, false
	}
	plain := bearerToken(r)
	if plain == "" {
		return refuse(http.StatusUnauthorized, "missing or invalid token")
	}
	auth, err := s.deps.Tokens.UserForToken(r.Context(), plain)
	if errors.Is(err, store.ErrTokenInvalid) {
		return refuse(http.StatusUnauthorized, "missing or invalid token")
	}
	if err != nil {
		log.Printf("bearer token lookup: %v", err)
		return refuse(http.StatusServiceUnavailable, "token check unavailable")
	}

	// The token's own permission binds super-admins too.
	ownerMay := auth.OwnerLookup
	switch use {
	case useScan:
		if !auth.Perms.Scan {
			return refuse(http.StatusForbidden, "this token cannot send scans")
		}
	case useReadKills:
		if !auth.Perms.ReadKills {
			return refuse(http.StatusForbidden, "this token cannot read kill activity")
		}
		ownerMay = ownerMay && auth.OwnerReadAPI
	default:
		return refuse(http.StatusForbidden, "forbidden")
	}
	if ownerMay {
		return auth, true
	}

	// Configured super-admins always have every permission.
	super, err := s.auth.accountSuperAdmin(r.Context(), auth.UserID)
	switch {
	case err != nil:
		log.Printf("bearer token owner check: %v", err)
		return refuse(http.StatusServiceUnavailable, "token check unavailable")
	case super:
		return auth, true
	case !auth.OwnerLookup:
		return refuse(http.StatusForbidden, "this account no longer has access")
	default:
		return refuse(http.StatusForbidden, "this account may not read kill activity")
	}
}

// handleDesktopScan is POST /api/v1/scans for eve-maj-preview: bearer-token
// authenticated, no cookies.
func (s *Server) handleDesktopScan(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	auth, ok := s.bearerAuth(w, r, useScan)
	if !ok {
		return
	}
	if ok, wait := s.tokenLimit.allow(auth.TokenID, s.deps.Now()); !ok {
		secs := max(1, int(math.Ceil(wait.Seconds())))
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeError(w, http.StatusTooManyRequests, "too many scans; slow down")
		return
	}

	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2*int64(s.deps.ScanLimits.MaxBytes)))
	if err != nil {
		if _, tooBig := errors.AsType[*http.MaxBytesError](err); tooBig {
			writeError(w, http.StatusRequestEntityTooLarge, s.deps.ScanLimits.TooLargeMessage())
			return
		}
		writeError(w, http.StatusUnprocessableEntity, "unreadable request body")
		return
	}
	var body struct {
		Text      string          `json:"text"`
		System    json.RawMessage `json:"system"`
		Character string          `json:"character"`
		Client    string          `json:"client"`
	}
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(&body); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid JSON body")
		return
	}
	// An unrecognised system must not drop the scan (a 422 here means "no
	// names found" to the desktop app): score it as an unknown system and
	// say so in the response.
	systemID, err := s.resolveSystem(body.System)
	systemResolved := err == nil
	if err != nil {
		systemID = 0
	}
	character := truncateRunes(strings.TrimSpace(body.Character), maxCharacterLen)
	cur, err := s.submitScan(ctx, auth.UserID, body.Text, systemID, character, "desktop")
	if err != nil {
		s.writeScanError(w, err)
		return
	}
	if c := strings.TrimSpace(body.Client); c != "" {
		log.Printf("desktop scan: client=%q", truncateRunes(c, maxClientLen))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"delivered": s.deps.Hub.HasUserPage(cur.ID, auth.UserID),
		"url":       strings.TrimRight(s.deps.PublicBaseURL, "/") + "/",
		"session":   cur.ID,
		// false when a system was sent but not recognised.
		"system_resolved": systemResolved,
	})
}
