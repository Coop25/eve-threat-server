package zkill

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// Envelope is one R2Z2 ephemeral killmail.
type Envelope struct {
	KillmailID      int64           `json:"killmail_id"`
	Hash            string          `json:"hash"`
	ESI             json.RawMessage `json:"esi"`
	ZKB             json.RawMessage `json:"zkb"`
	SequenceID      int64           `json:"sequence_id"`
	SequenceUpdated *int64          `json:"sequence_updated"`
}

// SequencePointer reads the current sequence number. It refuses (without a
// request) when called again within 5 minutes.
func (c *Client) SequencePointer(ctx context.Context) (int64, error) {
	if err := c.checkBanned(); err != nil {
		return 0, err
	}
	c.mu.Lock()
	now := c.o.Now()
	if !c.lastPointer.IsZero() && now.Sub(c.lastPointer) < pointerMinInterval {
		c.mu.Unlock()
		return 0, ErrPointerTooSoon
	}
	c.lastPointer = now
	c.mu.Unlock()

	resp, err := c.get(ctx, &c.r2z2, c.o.BaseR2Z2+"/ephemeral/sequence.json", whole)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return 0, err
	}
	var obj struct {
		Sequence *int64 `json:"sequence"`
	}
	if err := json.Unmarshal(body, &obj); err == nil && obj.Sequence != nil {
		return *obj.Sequence, nil
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(string(body)), 10, 64); err == nil {
		return n, nil
	}
	return 0, fmt.Errorf("zkill: unrecognized sequence.json body")
}

// Sequence fetches ephemeral killmail number seq. ErrNotFound means not yet published.
func (c *Client) Sequence(ctx context.Context, seq int64) (Envelope, error) {
	var e Envelope
	resp, err := c.get(ctx, &c.r2z2, fmt.Sprintf("%s/ephemeral/%d.json", c.o.BaseR2Z2, seq), whole)
	if err != nil {
		return e, err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&e); err != nil {
		return Envelope{}, fmt.Errorf("zkill: decode sequence %d: %w", seq, err)
	}
	return e, nil
}

// DayTotals returns killmail counts keyed by "YYYYMMDD".
func (c *Client) DayTotals(ctx context.Context) (map[string]int, error) {
	resp, err := c.get(ctx, &c.r2z2, c.o.BaseR2Z2+"/history/totals.json", whole)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var m map[string]int
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		return nil, fmt.Errorf("zkill: decode totals: %w", err)
	}
	return m, nil
}

// RawDay streams the history file for day (UTC), calling fn per killmail in
// file order. The file is never held in memory whole. A body that sends
// nothing for Options.StreamIdleTimeout fails with ErrStalled.
func (c *Client) RawDay(ctx context.Context, day time.Time, fn func(id int64, esi json.RawMessage) error) error {
	url := fmt.Sprintf("%s/history/raw/%s.json", c.o.BaseR2Z2, day.UTC().Format("20060102"))
	resp, err := c.get(ctx, &c.r2z2, url, stream)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(resp.Body)
	if tok, err := dec.Token(); err != nil {
		return fmt.Errorf("zkill: raw day: %w", err)
	} else if d, ok := tok.(json.Delim); !ok || d != '{' {
		return fmt.Errorf("zkill: raw day: expected object, got %v", tok)
	}
	for dec.More() {
		if err := ctx.Err(); err != nil {
			return err
		}
		keyTok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("zkill: raw day: %w", err)
		}
		key, _ := keyTok.(string)
		id, err := strconv.ParseInt(key, 10, 64)
		if err != nil {
			return fmt.Errorf("zkill: raw day: bad killmail id %q", key)
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return fmt.Errorf("zkill: raw day: killmail %d: %w", id, err)
		}
		if err := fn(id, raw); err != nil {
			return err
		}
	}
	if _, err := dec.Token(); err != nil {
		return fmt.Errorf("zkill: raw day: %w", err)
	}
	return nil
}
