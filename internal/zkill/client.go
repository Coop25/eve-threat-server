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

	defaultRequestTimeout    = 30 * time.Second
	defaultStreamIdleTimeout = 60 * time.Second
)

var (
	ErrNotFound       = errors.New("zkill: not found")
	ErrBanned         = errors.New("zkill: banned (HTTP 403)")
	ErrPointerTooSoon = errors.New("zkill: sequence pointer read less than 5 minutes ago")
	// ErrStalled means a streamed body sent nothing for StreamIdleTimeout.
	ErrStalled = errors.New("zkill: response body stalled")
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
	// RequestTimeout bounds a whole small request (pointer, sequence,
	// totals, query API), body included. Default 30s.
	RequestTimeout time.Duration
	// StreamIdleTimeout cancels a streamed day file that sends no bytes for
	// this long. Default 60s.
	StreamIdleTimeout time.Duration
	// Observe, when set, is told the outcome of every HTTP attempt: kind is
	// "r2z2" or "api"; outcome is "2xx", "403", "404", "429", "5xx",
	// "other" or "error" (no response).
	Observe func(kind, outcome string)
	HTTP    *http.Client
	Now     func() time.Time
	Sleep   func(context.Context, time.Duration) error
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
	if o.RequestTimeout <= 0 {
		o.RequestTimeout = defaultRequestTimeout
	}
	if o.StreamIdleTimeout <= 0 {
		o.StreamIdleTimeout = defaultStreamIdleTimeout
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

// bodyLimit says how long a request may take once its pacing slot comes up.
type bodyLimit int

const (
	// whole bounds the request, body included, by Options.RequestTimeout.
	whole bodyLimit = iota
	// stream cancels the request when the body sends nothing for
	// Options.StreamIdleTimeout, however long it takes in total.
	stream
)

// get performs a paced GET and maps status codes. On success the caller
// closes the body, which also releases the request's timer.
func (c *Client) get(ctx context.Context, s *spacer, url string, lim bodyLimit) (*http.Response, error) {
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
	// The limits start after the pacing wait, which is not the server's fault.
	var rctx context.Context
	var cancel func()
	var idle *idleWatch
	if lim == stream {
		cctx, cancelCause := context.WithCancelCause(ctx)
		rctx = cctx
		idle = &idleWatch{t: time.AfterFunc(c.o.StreamIdleTimeout, func() { cancelCause(ErrStalled) }), d: c.o.StreamIdleTimeout, ctx: cctx}
		cancel = func() { idle.t.Stop(); cancelCause(context.Canceled) }
	} else {
		rctx, cancel = context.WithTimeout(ctx, c.o.RequestTimeout)
	}
	kind := "r2z2"
	if s == &c.api {
		kind = "api"
	}
	resp, err := c.do(rctx, kind, url)
	if err != nil {
		cancel()
		if idle != nil {
			err = idle.wrap(err)
		}
		return nil, err
	}
	resp.Body = &limitedBody{ReadCloser: resp.Body, cancel: cancel, idle: idle}
	return resp, nil
}

// limitedBody releases the request's timer on Close and, for a stream,
// restarts the idle timer whenever bytes arrive.
type limitedBody struct {
	io.ReadCloser
	cancel func()
	idle   *idleWatch
}

func (b *limitedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if b.idle != nil {
		if n > 0 {
			b.idle.t.Reset(b.idle.d)
		}
		if err != nil {
			err = b.idle.wrap(err)
		}
	}
	return n, err
}

func (b *limitedBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

// idleWatch cancels a streamed request after d without bytes.
type idleWatch struct {
	t   *time.Timer
	d   time.Duration
	ctx context.Context
}

// wrap reports a read cut short by the idle timer as ErrStalled.
func (w *idleWatch) wrap(err error) error {
	if errors.Is(context.Cause(w.ctx), ErrStalled) && !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: nothing received for %s (%v)", ErrStalled, w.d, err)
	}
	return err
}

// do sends the request and maps status codes. On success the caller closes the body.
func (c *Client) do(ctx context.Context, kind, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.o.UserAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := c.o.HTTP.Do(req)
	if err != nil {
		c.observe(kind, "error")
		return nil, err
	}
	c.observe(kind, outcome(resp.StatusCode))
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

func (c *Client) observe(kind, outcome string) {
	if c.o.Observe != nil {
		c.o.Observe(kind, outcome)
	}
}

// outcome buckets an HTTP status for Options.Observe.
func outcome(code int) string {
	switch {
	case code >= 200 && code < 300:
		return "2xx"
	case code == http.StatusForbidden, code == http.StatusNotFound, code == http.StatusTooManyRequests:
		return strconv.Itoa(code)
	case code >= 500:
		return "5xx"
	}
	return "other"
}
