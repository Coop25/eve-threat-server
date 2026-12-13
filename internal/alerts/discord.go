package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

const (
	maxContentRunes = 2000 // Discord's message limit
	attemptTimeout  = 10 * time.Second
	retryWait       = 5 * time.Second
	maxRetryAfter   = 60 * time.Second
)

// Discord posts messages to a Discord channel webhook. The URL is a secret:
// it never appears in errors.
type Discord struct {
	url    string
	client *http.Client
	// Sleep waits between attempts; tests replace it.
	Sleep func(ctx context.Context, d time.Duration) error
}

// NewDiscord builds a notifier for the webhook URL. A nil client gets a
// default one.
func NewDiscord(url string, client *http.Client) *Discord {
	if client == nil {
		client = &http.Client{}
	}
	return &Discord{url: url, client: client, Sleep: sleepCtx}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Notify posts text, cut to Discord's 2000 characters, with mentions off.
// A 429, a 5xx or a failed request is retried once.
func (d *Discord) Notify(ctx context.Context, text string) error {
	if r := []rune(text); len(r) > maxContentRunes {
		text = string(r[:maxContentRunes])
	}
	body, err := json.Marshal(map[string]any{
		"content":          text,
		"username":         "eve-threat-server",
		"allowed_mentions": map[string]any{"parse": []string{}},
	})
	if err != nil {
		return err
	}
	wait, err := d.post(ctx, body)
	if err == nil || wait == 0 {
		return err
	}
	if err := d.Sleep(ctx, wait); err != nil {
		return err
	}
	_, err = d.post(ctx, body)
	return err
}

// post makes one attempt. retry is how long to wait before the retry, or 0
// when the failure is not worth retrying.
func (d *Discord) post(ctx context.Context, body []byte) (retry time.Duration, err error) {
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.url, bytes.NewReader(body))
	if err != nil {
		return 0, errors.New("alert webhook: bad URL")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.client.Do(req)
	if err != nil {
		// *url.Error carries the URL; say only that it failed.
		return retryWait, errors.New("alert webhook: request failed")
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return 0, nil
	case resp.StatusCode == http.StatusTooManyRequests:
		return retryAfter(data, resp.Header), fmt.Errorf("alert webhook: HTTP %d", resp.StatusCode)
	case resp.StatusCode >= 500:
		return retryWait, fmt.Errorf("alert webhook: HTTP %d", resp.StatusCode)
	}
	return 0, fmt.Errorf("alert webhook: HTTP %d", resp.StatusCode)
}

// retryAfter reads Discord's retry_after (seconds, JSON body), then the
// Retry-After header, then falls back to 5 s; capped at 60 s.
func retryAfter(body []byte, h http.Header) time.Duration {
	wait := retryWait
	var v struct {
		RetryAfter float64 `json:"retry_after"`
	}
	if json.Unmarshal(body, &v) == nil && v.RetryAfter > 0 {
		wait = time.Duration(v.RetryAfter * float64(time.Second))
	} else if n, err := strconv.ParseFloat(h.Get("Retry-After"), 64); err == nil && n > 0 {
		wait = time.Duration(n * float64(time.Second))
	}
	return min(wait, maxRetryAfter)
}
