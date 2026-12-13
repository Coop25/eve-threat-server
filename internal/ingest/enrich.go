package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/zkill"
)

const (
	// enrichQueueCap is the most characters waiting for enrichment.
	enrichQueueCap = 2000
	// enrichPageSize is how many killmails zKill returns per page.
	enrichPageSize = 200
	// enrichWindow is how far back archive kills are looked for.
	enrichWindow = 365 * 24 * time.Hour
	// enrichCooldown is how long a character is left alone after a completed
	// attempt, so pilots zKill cannot label are not re-fetched on every scan.
	enrichCooldown = time.Hour
)

// EnrichStore is the part of the store the enricher uses.
type EnrichStore interface {
	ArchiveMonthsForCharacters(ctx context.Context, ids []int64, since time.Time) (map[int64][]store.YearMonth, error)
	ApplyEnrichedLabels(ctx context.Context, items []store.EnrichedLabels) ([]int64, error)
	SetIngestError(ctx context.Context, msg string, banned bool) error
}

// MonthSource pages a character's killmails for a month; *zkill.Client
// satisfies it.
type MonthSource interface {
	CharacterMonth(ctx context.Context, characterID int64, year, month, page int) ([]zkill.APIKill, error)
}

// Enricher upgrades archive-labelled kills of scanned pilots to zKill's own
// labels, one character at a time, at the zKill client's API pace.
type Enricher struct {
	src        MonthSource
	st         EnrichStore
	onEnriched func([]int64)
	clock      Clock

	mu       sync.Mutex
	queue    []int64
	queued   map[int64]struct{}
	tried    map[int64]time.Time // completed attempts, for the cooldown
	inflight int64               // the character being enriched now, or 0
	full     bool                // the overflow was already logged
	stopped  bool                // zKill banned us: accept no more work
	wake     chan struct{}
	capacity int
}

// NewEnricher builds an enricher. onEnriched receives the characters whose
// kills were upgraded (never empty) and may be nil.
func NewEnricher(c MonthSource, st EnrichStore, onEnriched func([]int64)) *Enricher {
	return &Enricher{
		src: c, st: st, onEnriched: onEnriched,
		clock:  Clock{Now: time.Now, Sleep: sleepCtx},
		queued: map[int64]struct{}{}, tried: map[int64]time.Time{}, wake: make(chan struct{}, 1), capacity: enrichQueueCap,
	}
}

// SetClock replaces the clock (for tests). Call before Run.
func (e *Enricher) SetClock(c Clock) {
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Sleep == nil {
		c.Sleep = sleepCtx
	}
	e.clock = c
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

// Queue puts a scan's characters at the front of the queue, in the order
// given, so the newest scan (the capsuleers on screen now) is enriched
// first. Characters already waiting move up with it; the character being
// enriched right now and characters inside the cooldown are skipped. When
// the queue is over capacity the oldest waiting characters are dropped
// (logged once per overflow). Nothing is queued after a ban.
func (e *Enricher) Queue(characterIDs []int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stopped {
		return
	}
	now := e.clock.Now()
	var front []int64
	inFront := map[int64]bool{}
	added := false // something not already waiting
	for _, id := range characterIDs {
		if id == 0 || id == e.inflight || inFront[id] {
			continue
		}
		if _, waiting := e.queued[id]; !waiting {
			if at, ok := e.tried[id]; ok {
				if now.Sub(at) < enrichCooldown {
					continue
				}
				delete(e.tried, id)
			}
			added = true
		}
		inFront[id] = true
		front = append(front, id)
	}
	if len(front) == 0 {
		return
	}
	queue := make([]int64, 0, len(front)+len(e.queue))
	queue = append(queue, front...)
	for _, id := range e.queue {
		if !inFront[id] {
			queue = append(queue, id)
		}
	}
	for _, id := range front {
		e.queued[id] = struct{}{}
	}
	if len(queue) > e.capacity {
		for _, id := range queue[e.capacity:] {
			delete(e.queued, id)
		}
		queue = queue[:e.capacity]
		if !e.full {
			e.full = true
			log.Printf("enrich: queue full (%d), dropping the oldest waiting characters", e.capacity)
		}
	} else if len(queue) < e.capacity {
		e.full = false
	}
	e.queue = queue
	if !added {
		return // only moved up: the worker already knows about them
	}
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// QueueLen is how many characters are waiting.
func (e *Enricher) QueueLen() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.queue)
}

// attempted reports whether a completed attempt for the character is on record.
func (e *Enricher) attempted(id int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.tried[id]
	return ok
}

func (e *Enricher) pop() (int64, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.queue) == 0 {
		return 0, false
	}
	id := e.queue[0]
	e.queue = e.queue[1:]
	delete(e.queued, id)
	e.inflight = id
	return id, true
}

// finished ends the attempt on id; a successful one starts its cooldown.
func (e *Enricher) finished(id int64, succeeded bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inflight == id {
		e.inflight = 0
	}
	if succeeded {
		e.tried[id] = e.clock.Now()
	}
}

func (e *Enricher) stop() {
	e.mu.Lock()
	e.stopped = true
	e.queue, e.queued = nil, map[int64]struct{}{}
	e.mu.Unlock()
}

// Run processes the queue until ctx ends (returning ctx.Err()) or zKill bans
// the client (returning nil; the enricher then accepts no more work).
func (e *Enricher) Run(ctx context.Context) error {
	for {
		id, ok := e.pop()
		if !ok {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-e.wake:
			}
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		err := e.enrichCharacter(ctx, id)
		e.finished(id, err == nil)
		switch {
		case err == nil:
		case errors.Is(err, zkill.ErrBanned):
			log.Printf("enrich: zKill banned this client, stopping enrichment")
			if serr := e.st.SetIngestError(ctx, err.Error(), true); serr != nil {
				log.Printf("enrich: could not record ban: %v", serr)
			}
			e.stop()
			return nil
		case ctx.Err() != nil:
			return ctx.Err()
		default:
			log.Printf("enrich: character %d dropped: %v", id, err)
		}
	}
}

// zkbLabels is the part of a zKill query-API zkb block the enricher copies.
type zkbLabels struct {
	Labels     *[]string `json:"labels"`
	NPC        bool      `json:"npc"`
	Solo       bool      `json:"solo"`
	Awox       bool      `json:"awox"`
	TotalValue float64   `json:"totalValue"`
}

func (e *Enricher) enrichCharacter(ctx context.Context, id int64) error {
	months, err := e.st.ArchiveMonthsForCharacters(ctx, []int64{id}, e.clock.Now().Add(-enrichWindow))
	if err != nil {
		return err
	}
	for _, ym := range months[id] {
		for page := 1; ; {
			kills, err := e.src.CharacterMonth(ctx, id, ym.Year, ym.Month, page)
			var ra *zkill.RetryAfterError
			if errors.As(err, &ra) {
				if err := e.clock.Sleep(ctx, ra.Wait); err != nil {
					return err
				}
				continue // same page again
			}
			if err != nil {
				return err
			}
			if err := e.apply(ctx, kills); err != nil {
				return err
			}
			if len(kills) < enrichPageSize {
				break
			}
			page++
		}
	}
	return nil
}

func (e *Enricher) apply(ctx context.Context, kills []zkill.APIKill) error {
	items := make([]store.EnrichedLabels, 0, len(kills))
	for _, k := range kills {
		var z zkbLabels
		if len(k.ZKB) == 0 || json.Unmarshal(k.ZKB, &z) != nil || z.Labels == nil {
			continue
		}
		items = append(items, store.EnrichedLabels{
			KillmailID: k.KillmailID, Labels: *z.Labels,
			NPC: z.NPC, Solo: z.Solo, Awox: z.Awox, TotalValue: z.TotalValue,
		})
	}
	changed, err := e.st.ApplyEnrichedLabels(ctx, items)
	if err != nil {
		return err
	}
	if len(changed) > 0 && e.onEnriched != nil {
		e.onEnriched(changed)
	}
	return nil
}
