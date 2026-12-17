// Package esi is the client for the EVE ESI bulk endpoints (ids, affiliation, names)
// and a store-backed character resolver.
package esi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultBase is the ESI base URL including the path prefix.
	DefaultBase = "https://esi.evetech.net/latest"

	namesChunk        = 500
	idsChunk          = 1000
	errorLimitFloor   = 10
	defaultErrorReset = 60 * time.Second
	maxResponseBytes  = 8 << 20
	defaultHTTPTimout = 30 * time.Second
)

// Affiliation is a character's corporation and alliance (AllianceID 0 = none).
type Affiliation struct {
	CorporationID, AllianceID int64
}

// StatusError is a non-2xx ESI response.
type StatusError struct {
	Status int
	Body   string
}

func (e *StatusError) Error() string { return fmt.Sprintf("esi: HTTP %d: %s", e.Status, e.Body) }

// Client talks to ESI. Safe for concurrent use.
type Client struct {
	base      string
	userAgent string
	http      *http.Client

	// Now and Sleep default to real time; tests replace them.
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error

	// Observe, when set, is told the outcome of every request: "2xx",
	// "4xx", "5xx" or "error" (no response). Set it before first use.
	Observe func(outcome string)

	mu         sync.Mutex
	pauseUntil time.Time
	remain     int
	remainOK   bool
	// remainUntil is when ESI's error window that remain belongs to resets.
	remainUntil time.Time
	// counts are the requests since startup by outcome, for Stats.
	counts map[string]int
}

// NewClient builds a client. A nil httpClient gets a default with a timeout.
func NewClient(base, userAgent string, httpClient *http.Client) *Client {
	if base == "" {
		base = DefaultBase
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimout}
	}
	return &Client{
		base:      strings.TrimRight(base, "/"),
		userAgent: userAgent,
		http:      httpClient,
		Now:       time.Now,
		Sleep:     sleepCtx,
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// post sends body as JSON and decodes a 2xx response into out.
func (c *Client) post(ctx context.Context, path string, body, out any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPost, path, payload, out)
}

// get decodes a 2xx response to GET path into out.
func (c *Client) get(ctx context.Context, path string, out any) error {
	return c.do(ctx, http.MethodGet, path, nil, out)
}

// do sends one request (payload, when not nil, as JSON), waiting out a
// pause first, and decodes a 2xx response into out.
func (c *Client) do(ctx context.Context, method, path string, payload []byte, out any) error {
	c.mu.Lock()
	wait := c.pauseUntil.Sub(c.Now())
	c.mu.Unlock()
	if wait > 0 {
		if err := c.Sleep(ctx, wait); err != nil {
			return err
		}
	}

	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		c.observe("error")
		return fmt.Errorf("esi %s: %w", path, err)
	}
	defer resp.Body.Close()
	c.observe(statusClass(resp.StatusCode))
	c.noteErrorLimit(resp.Header)
	c.noteRateLimit(resp.StatusCode, resp.Header)

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("esi %s: read body: %w", path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		snippet := string(data)
		if len(snippet) > 200 {
			snippet = snippet[:200]
		}
		return &StatusError{Status: resp.StatusCode, Body: snippet}
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("esi %s: decode: %w", path, err)
	}
	return nil
}

// noteErrorLimit schedules a pause until the error window resets when the
// remaining budget is below the floor.
func (c *Client) noteErrorLimit(h http.Header) {
	remain, err := strconv.Atoi(h.Get("X-ESI-Error-Limit-Remain"))
	if err != nil {
		return
	}
	// A missing or unusable reset header counts as a full window,
	// conservatively.
	wait := defaultErrorReset
	if reset, err := strconv.Atoi(h.Get("X-ESI-Error-Limit-Reset")); err == nil && reset > 0 {
		wait = time.Duration(reset) * time.Second
	}
	until := c.Now().Add(wait)
	c.mu.Lock()
	c.remain, c.remainOK, c.remainUntil = remain, true, until
	c.mu.Unlock()
	if remain >= errorLimitFloor {
		return
	}
	c.mu.Lock()
	if until.After(c.pauseUntil) {
		c.pauseUntil = until
	}
	c.mu.Unlock()
}

// rateLimitPause is how long the client stops when ESI limits it and says
// nothing about when to come back, or when a route's token bucket is nearly
// empty (its tokens come back over a floating window we cannot see).
const rateLimitPause = time.Minute

// bucketFloorFraction is the share of a route's token bucket below which the
// client stops: ESI asks clients not to run at the limit.
const bucketFloorFraction = 0.1

// noteRateLimit pauses the client when ESI says it is limiting: a 429 (token
// bucket empty; Retry-After says for how long), a 420 (error limit reached;
// until the error window resets), or X-Ratelimit-Remaining nearly at zero.
func (c *Client) noteRateLimit(status int, h http.Header) {
	var wait time.Duration
	switch status {
	case http.StatusTooManyRequests, 420:
		wait = rateLimitPause
		if s, err := strconv.Atoi(h.Get("Retry-After")); err == nil && s > 0 {
			wait = time.Duration(s) * time.Second
		} else if s, err := strconv.Atoi(h.Get("X-ESI-Error-Limit-Reset")); err == nil && s > 0 {
			wait = time.Duration(s) * time.Second
		}
	default:
		remain, err := strconv.Atoi(h.Get("X-Ratelimit-Remaining"))
		if err != nil {
			return
		}
		limit := 0
		if l, _, ok := strings.Cut(h.Get("X-Ratelimit-Limit"), "/"); ok {
			limit, _ = strconv.Atoi(l)
		}
		floor := int(float64(limit) * bucketFloorFraction)
		if floor < errorLimitFloor {
			floor = errorLimitFloor
		}
		if remain >= floor {
			return
		}
		wait = rateLimitPause
	}
	until := c.Now().Add(wait)
	c.mu.Lock()
	if until.After(c.pauseUntil) {
		c.pauseUntil = until
	}
	c.mu.Unlock()
}

// ClientStats is what the client has seen since startup, for the admin page.
type ClientStats struct {
	// Requests by outcome: 2xx, 4xx (including 420 and 429), 5xx, and no
	// response at all (timeouts, connection errors).
	OK, ClientErrors, ServerErrors, NoResponse int
	// BudgetRemain is ESI's error budget left in the current window, which
	// resets at BudgetResets; BudgetKnown is false when no response in the
	// current window carried one (the budget is then full).
	BudgetRemain int
	BudgetResets time.Time
	BudgetKnown  bool
	// Paused is whether the client is holding requests back now.
	Paused bool
}

// Stats returns the request counts and ESI's error budget.
func (c *Client) Stats() ClientStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.Now()
	s := ClientStats{
		OK: c.counts["2xx"], ClientErrors: c.counts["4xx"], ServerErrors: c.counts["5xx"], NoResponse: c.counts["error"],
		Paused: now.Before(c.pauseUntil),
	}
	if c.remainOK && now.Before(c.remainUntil) {
		s.BudgetRemain, s.BudgetResets, s.BudgetKnown = c.remain, c.remainUntil, true
	}
	return s
}

// Paused reports whether the client is holding requests back because ESI is
// limiting it. A caller that must not wait can skip its call instead.
func (c *Client) Paused() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Now().Before(c.pauseUntil)
}

// ErrorLimitRemain is the last X-ESI-Error-Limit-Remain ESI sent; ok is
// false until a response carried one.
func (c *Client) ErrorLimitRemain() (remain int, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.remain, c.remainOK
}

// ErrorBudget is ErrorLimitRemain while it still holds: ok is false once
// ESI's error window it came from has reset (the budget is full again), and
// before any response carried one.
func (c *Client) ErrorBudget() (remain int, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.remainOK || !c.Now().Before(c.remainUntil) {
		return 0, false
	}
	return c.remain, true
}

func (c *Client) observe(outcome string) {
	c.mu.Lock()
	if c.counts == nil {
		c.counts = map[string]int{}
	}
	c.counts[outcome]++
	c.mu.Unlock()
	if c.Observe != nil {
		c.Observe(outcome)
	}
}

// statusClass buckets an HTTP status for Observe.
func statusClass(code int) string {
	switch {
	case code >= 200 && code < 300:
		return "2xx"
	case code >= 500:
		return "5xx"
	}
	return "4xx"
}

// idName is a resolved character with ESI's canonical spelling.
type idName struct {
	ID   int64
	Name string
}

// resolveCharacters is ResolveNames keeping the canonical name; keyed by
// lowercased input name.
func (c *Client) resolveCharacters(ctx context.Context, names []string) (map[string]idName, error) {
	out := make(map[string]idName)
	for start := 0; start < len(names); start += namesChunk {
		chunk := names[start:min(start+namesChunk, len(names))]
		var res struct {
			Characters []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"characters"`
		}
		err := c.post(ctx, "/universe/ids/", chunk, &res)
		if se, ok := err.(*StatusError); ok && se.Status == http.StatusNotFound {
			err = nil // nothing resolved
		}
		if err != nil {
			return nil, err
		}
		for _, ch := range res.Characters {
			out[strings.ToLower(ch.Name)] = idName{ID: ch.ID, Name: ch.Name}
		}
	}
	return out, nil
}

// ResolveNames maps character names to IDs via POST /universe/ids/. The result
// is keyed by lowercased name; names ESI does not know are absent.
func (c *Client) ResolveNames(ctx context.Context, names []string) (map[string]int64, error) {
	res, err := c.resolveCharacters(ctx, names)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(res))
	for k, v := range res {
		out[k] = v.ID
	}
	return out, nil
}

// Affiliations returns corporation/alliance for character IDs via POST /characters/affiliation/.
func (c *Client) Affiliations(ctx context.Context, ids []int64) (map[int64]Affiliation, error) {
	out := make(map[int64]Affiliation)
	for start := 0; start < len(ids); start += idsChunk {
		chunk := ids[start:min(start+idsChunk, len(ids))]
		var res []struct {
			CharacterID   int64 `json:"character_id"`
			CorporationID int64 `json:"corporation_id"`
			AllianceID    int64 `json:"alliance_id"`
		}
		if err := c.post(ctx, "/characters/affiliation/", chunk, &res); err != nil {
			return nil, err
		}
		for _, r := range res {
			out[r.CharacterID] = Affiliation{CorporationID: r.CorporationID, AllianceID: r.AllianceID}
		}
	}
	return out, nil
}

// Names returns names for IDs of any category via POST /universe/names/.
func (c *Client) Names(ctx context.Context, ids []int64) (map[int64]string, error) {
	out := make(map[int64]string)
	for start := 0; start < len(ids); start += idsChunk {
		chunk := ids[start:min(start+idsChunk, len(ids))]
		var res []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		}
		if err := c.post(ctx, "/universe/names/", chunk, &res); err != nil {
			return nil, err
		}
		for _, r := range res {
			out[r.ID] = r.Name
		}
	}
	return out, nil
}

// ErrPaused is returned instead of calling ESI while the client is paused.
var ErrPaused = errors.New("esi: paused while ESI is limiting this server")

// NamedID is an ID's name and category ("character", "corporation",
// "alliance", ...) from /universe/names/.
type NamedID struct {
	Name     string
	Category string
}

// ResolveIDs names IDs of any category via POST /universe/names/. ESI fails
// the whole call with 404 when one ID is unknown, so a 404 splits the IDs in
// two and tries each half, down to the unknown IDs, which come back as
// invalid. It returns ErrPaused, without calling, while the client is paused
// (a split stops there too).
func (c *Client) ResolveIDs(ctx context.Context, ids []int64) (map[int64]NamedID, []int64, error) {
	out := make(map[int64]NamedID, len(ids))
	var invalid []int64
	var resolve func(ids []int64) error
	resolve = func(ids []int64) error {
		if c.Paused() {
			return ErrPaused
		}
		var res []struct {
			ID       int64  `json:"id"`
			Name     string `json:"name"`
			Category string `json:"category"`
		}
		err := c.post(ctx, "/universe/names/", ids, &res)
		var se *StatusError
		if errors.As(err, &se) && se.Status == http.StatusNotFound {
			if len(ids) == 1 {
				invalid = append(invalid, ids[0])
				return nil
			}
			half := len(ids) / 2
			if err := resolve(ids[:half]); err != nil {
				return err
			}
			return resolve(ids[half:])
		}
		if err != nil {
			return err
		}
		for _, r := range res {
			out[r.ID] = NamedID{Name: r.Name, Category: r.Category}
		}
		return nil
	}
	for start := 0; start < len(ids); start += idsChunk {
		if err := resolve(ids[start:min(start+idsChunk, len(ids))]); err != nil {
			return out, invalid, err
		}
	}
	return out, invalid, nil
}

// lookupKinds maps a list entry kind to its /universe/ids/ category.
var lookupKinds = map[string]string{"character": "characters", "corporation": "corporations", "alliance": "alliances"}

// LookupID finds one capsuleer, corporation or alliance (kind "character",
// "corporation" or "alliance") by exact name via POST /universe/ids/,
// returning ESI's spelling. A name ESI does not know is not an error.
func (c *Client) LookupID(ctx context.Context, kind, name string) (id int64, canonical string, found bool, err error) {
	category, ok := lookupKinds[kind]
	if !ok {
		return 0, "", false, fmt.Errorf("esi: unknown kind %q", kind)
	}
	var res map[string][]struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	err = c.post(ctx, "/universe/ids/", []string{name}, &res)
	if se, ok := err.(*StatusError); ok && se.Status == http.StatusNotFound {
		return 0, "", false, nil
	}
	if err != nil {
		return 0, "", false, err
	}
	for _, m := range res[category] {
		if strings.EqualFold(m.Name, name) {
			return m.ID, m.Name, true, nil
		}
	}
	return 0, "", false, nil
}

// NamedEntity is a corporation or alliance ESI found by name.
type NamedEntity struct {
	ID   int64
	Name string
	Kind string // "corporation" or "alliance"
}

// LookupEntities finds the corporations and alliances called exactly name
// (case ignored) in one POST /universe/ids/ call. While ESI is limiting the
// client it returns nothing at once rather than wait.
func (c *Client) LookupEntities(ctx context.Context, name string) ([]NamedEntity, error) {
	if c.Paused() {
		return nil, nil
	}
	var res map[string][]struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	err := c.post(ctx, "/universe/ids/", []string{name}, &res)
	if se, ok := err.(*StatusError); ok && se.Status == http.StatusNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []NamedEntity
	for _, kind := range []string{"alliance", "corporation"} {
		for _, m := range res[lookupKinds[kind]] {
			if strings.EqualFold(m.Name, name) {
				out = append(out, NamedEntity{ID: m.ID, Name: m.Name, Kind: kind})
			}
		}
	}
	return out, nil
}

// ServerStatus is Tranquility's state from GET /status/.
type ServerStatus struct {
	Players       int       `json:"players"`
	ServerVersion string    `json:"server_version"`
	StartTime     time.Time `json:"start_time"`
	// VIP is true while the server is up but open to CCP staff only, as at
	// the end of a long downtime.
	VIP bool `json:"vip"`
}

// ServerStatus asks ESI whether Tranquility is up. During downtime ESI
// answers it with an error (503 or 504) or not at all.
func (c *Client) ServerStatus(ctx context.Context) (ServerStatus, error) {
	var st ServerStatus
	err := c.get(ctx, "/status/", &st)
	return st, err
}
