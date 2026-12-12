// Package zkill is the HTTP client for R2Z2 (live and history) and the zKillboard query API.
package zkill

import (
	"context"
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
	DefaultBaseR2Z2 = "https://r2z2.zkillboard.com"
	DefaultBaseAPI  = "https://zkillboard.com"

	defaultR2Z2RPS     = 4.0
	defaultAPIInterval = 2 * time.Second
	defaultRetryAfter  = 10 * time.Second
	pointerMinInterval = 5 * time.Minute
)

var (
	ErrNotFound       = errors.New("zkill: not found")
	ErrBanned         = errors.New("zkill: banned (HTTP 403)")
	ErrPointerTooSoon = errors.New("zkill: sequence pointer read less than 5 minutes ago")
)

// RetryAfterError is returned on HTTP 429.
type RetryAfterError struct{ Wait time.Duration }

func (e *RetryAfterError) Error() string {
	return fmt.Sprintf("zkill: rate limited, retry after %s", e.Wait)
}

// Options configures a Client. Zero values get defaults.
type Options struct {
	BaseR2Z2, BaseAPI string
	UserAgent         string
	R2Z2RPS           float64
	APIInterval       time.Duration
	HTTP              *http.Client
	Now               func() time.Time
	Sleep             func(context.Context, time.Duration) error
}

// Client talks to R2Z2 and the zKill query API. Safe for concurrent use.
type Client struct {
	o Options

	r2z2 spacer
	api  spacer

	mu          sync.Mutex
	banned      bool
	banReason   string
	lastPointer time.Time
}

// spacer hands out request slots at least interval apart.
type spacer struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

func NewClient(o Options) *Client {
	if o.BaseR2Z2 == "" {
		o.BaseR2Z2 = DefaultBaseR2Z2
	}
	if o.BaseAPI == "" {
		o.BaseAPI = DefaultBaseAPI
	}
	o.BaseR2Z2 = strings.TrimRight(o.BaseR2Z2, "/")
	o.BaseAPI = strings.TrimRight(o.BaseAPI, "/")
	if o.R2Z2RPS <= 0 {
		o.R2Z2RPS = defaultR2Z2RPS
	}
	if o.APIInterval <= 0 {
		o.APIInterval = defaultAPIInterval
	}
	if o.HTTP == nil {
		o.HTTP = &http.Client{}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Sleep == nil {
		o.Sleep = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		}
	}
	c := &Client{o: o}
	c.r2z2.interval = time.Duration(float64(time.Second) / o.R2Z2RPS)
	c.api.interval = o.APIInterval
	return c
}

// Banned reports whether a 403 has stopped all traffic, and why.
func (c *Client) Banned() (bool, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.banned, c.banReason
}

func (c *Client) checkBanned() error {
	if b, _ := c.Banned(); b {
		return ErrBanned
	}
	return nil
}

func (c *Client) wait(ctx context.Context, s *spacer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	now := c.o.Now()
	if s.next.Before(now) {
		s.next = now
	}
	slot := s.next
	s.next = slot.Add(s.interval)
	s.mu.Unlock()
	if d := slot.Sub(now); d > 0 {
		return c.o.Sleep(ctx, d)
	}
	return nil
}

// get performs a paced GET and maps status codes. On success the caller closes the body.
func (c *Client) get(ctx context.Context, s *spacer, url string) (*http.Response, error) {
	if err := c.checkBanned(); err != nil {
		return nil, err
	}
	if err := c.wait(ctx, s); err != nil {
		return nil, err
	}
	// A ban may have landed while this call waited for its slot.
	if err := c.checkBanned(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.o.UserAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := c.o.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close()
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
	switch {
	case resp.StatusCode == http.StatusForbidden:
		reason := fmt.Sprintf("HTTP 403 from %s: %s", req.URL.Host, strings.TrimSpace(string(snippet)))
		c.mu.Lock()
		if !c.banned {
			c.banned, c.banReason = true, reason
		}
		c.mu.Unlock()
		return nil, ErrBanned
	case resp.StatusCode == http.StatusNotFound:
		return nil, ErrNotFound
	case resp.StatusCode == http.StatusTooManyRequests:
		wait := defaultRetryAfter
		if n, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && n > 0 {
			wait = time.Duration(n) * time.Second
		}
		return nil, &RetryAfterError{Wait: wait}
	}
	return nil, fmt.Errorf("zkill: %s: unexpected status %d", url, resp.StatusCode)
}
