// Package killfeed receives every committed live kill from the ingester,
// names it once and fans it out to the map pages' streams. Publish never
// blocks; a subscriber that falls behind is dropped.
package killfeed

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
)

const (
	// queueBuffer is how many kills may wait to be named; more are dropped.
	queueBuffer = 256
	// subBuffer is how many kills a page may fall behind before it is dropped
	// (EventSource reconnects and reloads).
	subBuffer = 64
	// batchSize is the most kills named in one Namer call.
	batchSize = 50
	// maxAge is how old a kill may be on arrival and still be pinged.
	maxAge = time.Hour
)

// Kill is a named live kill as sent to map pages.
type Kill struct {
	KillmailID int64     `json:"killmail_id"`
	Time       time.Time `json:"time"`
	SystemID   int32     `json:"system_id"`
	// SystemName and SystemSecurity come from static data; empty and nil
	// when the system is unknown.
	SystemName     string   `json:"system_name,omitempty"`
	SystemSecurity *float64 `json:"system_security,omitempty"`
	// RegionName is the system's region; empty when unknown.
	RegionName    string   `json:"region_name,omitempty"`
	Victim        Party    `json:"victim"`
	TotalValue    float64  `json:"total_value"`
	AttackerCount int      `json:"attacker_count"`
	Labels        []string `json:"labels"`
	Ganked        bool     `json:"ganked"`
	// AttackerIDs is the distinct capsuleer, corporation and alliance IDs of
	// the player attackers, ascending, so pages can match them against the
	// watchlist. EVE IDs do not overlap between those kinds.
	AttackerIDs []int64 `json:"attacker_ids,omitempty"`
}

// Party is a victim with IDs and, where known, names.
type Party struct {
	CharacterID     int64  `json:"character_id,omitempty"`
	CharacterName   string `json:"character_name,omitempty"`
	CorporationID   int64  `json:"corporation_id,omitempty"`
	CorporationName string `json:"corporation_name,omitempty"`
	AllianceID      int64  `json:"alliance_id,omitempty"`
	AllianceName    string `json:"alliance_name,omitempty"`
	ShipTypeID      int32  `json:"ship_type_id,omitempty"`
	ShipName        string `json:"ship_name,omitempty"`
	// ShipGroup is the ship's group name, e.g. "Assault Frigate".
	ShipGroup string `json:"ship_group,omitempty"`
}

// Namer fills names from caches only (no ESI calls). It returns one Kill per
// input killmail, in order; FromKillmail builds the unnamed Kill.
type Namer interface {
	Name(ctx context.Context, kms []killmail.Killmail) []Kill
}

// FromKillmail converts a killmail to a Kill with IDs and no names.
func FromKillmail(km killmail.Killmail) Kill {
	labels := km.Labels
	if labels == nil {
		labels = []string{} // JSON [] not null
	}
	return Kill{
		KillmailID: km.ID, Time: km.Time, SystemID: km.SystemID,
		Victim: Party{
			CharacterID: km.Victim.CharacterID, CorporationID: km.Victim.CorporationID,
			AllianceID: km.Victim.AllianceID, ShipTypeID: km.Victim.ShipTypeID,
		},
		TotalValue: km.TotalValue, AttackerCount: km.AttackerCount,
		Labels: labels, Ganked: slices.Contains(km.Labels, "ganked"),
		AttackerIDs: attackerIDs(km.Attackers),
	}
}

// attackerIDs returns the attackers' distinct non-zero character,
// corporation and alliance IDs, ascending; nil when there are none.
func attackerIDs(as []killmail.Attacker) []int64 {
	var ids []int64
	for _, a := range as {
		for _, id := range []int64{a.CharacterID, a.CorporationID, a.AllianceID} {
			if id != 0 {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// Counts reports whether a kill counts on the map: not NPC, not padding.
func Counts(km killmail.Killmail) bool {
	return !km.NPC && !slices.Contains(km.Labels, "padding")
}

// Filler fills the name caches for a batch of kills before the Namer reads
// them (looking up names the caches lack). It must give up when ctx ends.
type Filler interface {
	Fill(ctx context.Context, kms []killmail.Killmail)
}

// Feed is the broadcaster.
type Feed struct {
	namer Namer
	// filler, when set, runs on each batch before naming: Run gathers kills
	// for up to gather first, and gives the filler fillTimeout.
	filler      Filler
	gather      time.Duration
	fillTimeout time.Duration
	onMap       func(systemID int32) bool
	now         func() time.Time
	queue       chan killmail.Killmail
	dropped     atomic.Uint64

	mu   sync.Mutex
	done bool
	subs map[*Sub]struct{}
}

// New returns a feed. Call Run to start it.
func New(namer Namer, onMap func(systemID int32) bool, now func() time.Time) *Feed {
	return &Feed{
		namer: namer, onMap: onMap, now: now,
		queue: make(chan killmail.Killmail, queueBuffer),
		subs:  map[*Sub]struct{}{},
	}
}

// SetFiller makes Run gather kills for up to gather, then let fl fill the
// name caches (for at most timeout) before naming and publishing them. Call
// it before Run.
func (f *Feed) SetFiller(fl Filler, gather, timeout time.Duration) {
	f.filler, f.gather, f.fillTimeout = fl, gather, timeout
}

// Dropped is how many kills were discarded because the queue was full.
func (f *Feed) Dropped() uint64 { return f.dropped.Load() }

// Publish queues a committed kill. It never blocks: filtered kills are
// ignored and a full queue drops the kill.
func (f *Feed) Publish(km killmail.Killmail) {
	if !Counts(km) || !f.onMap(km.SystemID) || f.now().Sub(km.Time) > maxAge {
		return
	}
	select {
	case f.queue <- km:
	default:
		f.dropped.Add(1)
	}
}

// Run names queued kills in batches and fans them out until ctx ends. It
// returns ctx.Err() and closes every subscription.
func (f *Feed) Run(ctx context.Context) error {
	defer f.shutdown()
	for {
		var batch []killmail.Killmail
		select {
		case <-ctx.Done():
			return ctx.Err()
		case km := <-f.queue:
			batch = append(batch, km)
		}
		if f.filler != nil && f.gather > 0 {
			// Wait a moment for more kills, so one lookup covers them all.
			timer := time.NewTimer(f.gather)
		gather:
			for len(batch) < batchSize {
				select {
				case <-ctx.Done():
					timer.Stop()
					return ctx.Err()
				case km := <-f.queue:
					batch = append(batch, km)
				case <-timer.C:
					break gather
				}
			}
			timer.Stop()
		}
	fill:
		for len(batch) < batchSize {
			select {
			case km := <-f.queue:
				batch = append(batch, km)
			default:
				break fill
			}
		}
		if f.filler != nil {
			fctx, cancel := context.WithTimeout(ctx, f.fillTimeout)
			f.filler.Fill(fctx, batch)
			cancel()
		}
		kills := f.namer.Name(ctx, batch)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		f.mu.Lock()
		for _, k := range kills {
			for s := range f.subs {
				select {
				case s.ch <- k:
				default:
					f.closeLocked(s)
				}
			}
		}
		f.mu.Unlock()
	}
}

func (f *Feed) shutdown() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.done = true
	for s := range f.subs {
		f.closeLocked(s)
	}
}

func (f *Feed) closeLocked(s *Sub) {
	if _, ok := f.subs[s]; !ok {
		return
	}
	delete(f.subs, s)
	close(s.ch)
}

// Sub is one subscriber.
type Sub struct {
	f  *Feed
	ch chan Kill
}

// Subscribe adds a subscriber. After Run has exited the returned Sub's
// channel is already closed.
func (f *Feed) Subscribe() *Sub {
	s := &Sub{f: f, ch: make(chan Kill, subBuffer)}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.done {
		close(s.ch)
		return s
	}
	f.subs[s] = struct{}{}
	return s
}

// Events is closed when the subscriber is dropped or closed.
func (s *Sub) Events() <-chan Kill { return s.ch }

// Close ends the subscription; it is safe to call more than once.
func (s *Sub) Close() {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.closeLocked(s)
}
