package esi

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/store"
)

// badIDTTL is how long an ID ESI could not name is skipped before it is tried
// again (a new character can take a moment to appear in ESI).
const badIDTTL = 24 * time.Hour

// FeedNames fills the name caches for live kills: every victim's and
// attacker's character, corporation and alliance the caches do not know yet
// is looked up in one /universe/names/ call and saved. It never waits for ESI
// to stop limiting: while the client is paused, or ESI's error budget is
// below what the affiliation refresh leaves to scans, it skips the lookup.
// Safe for
// concurrent use, though the kill feed calls it from one goroutine.
type FeedNames struct {
	c  *Client
	st *store.Store
	// Now is replaceable in tests.
	Now func() time.Time

	mu     sync.Mutex
	bad    map[int64]time.Time // ID -> when to try it again
	status FeedNameStatus
}

// FeedNameStatus is what the feed's name lookups have done since startup,
// for the admin page.
type FeedNameStatus struct {
	// Lookups is how many batches were sent to ESI; Saved how many names
	// they added to the caches.
	Lookups, Saved int
	// Invalid is how many IDs ESI could not name; BadIDs how many of them
	// are being skipped now.
	Invalid, BadIDs int
	// Skipped is how many batches were not sent because ESI was limiting.
	Skipped int
	// Failures is how many lookups failed; LastError the latest failure.
	Failures  int
	LastError string
	// LastLookup is when the last batch was sent (zero: none yet).
	LastLookup time.Time
}

// NewFeedNames builds a FeedNames.
func NewFeedNames(c *Client, st *store.Store) *FeedNames {
	return &FeedNames{c: c, st: st, Now: time.Now, bad: map[int64]time.Time{}}
}

// Status returns the lookups' counters.
func (f *FeedNames) Status() FeedNameStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.status
	s.BadIDs = len(f.bad)
	return s
}

type affiliation struct {
	corp, alliance int64
	at             time.Time
}

// Fill looks up and caches the names the caches lack for the kills' victims
// and attackers. Failures are logged and counted, never returned: the kills
// go out with whatever names are cached.
func (f *FeedNames) Fill(ctx context.Context, kms []killmail.Killmail) {
	now := f.Now()
	affs := map[int64]affiliation{}
	var chars, ents []int64
	seen := map[int64]bool{}
	add := func(list *[]int64, id int64) {
		if id > 0 && !seen[id] {
			seen[id] = true
			*list = append(*list, id)
		}
	}
	party := func(char, corp, alliance int64, at time.Time) {
		if char > 0 {
			if a, ok := affs[char]; !ok || at.After(a.at) {
				affs[char] = affiliation{corp, alliance, at}
			}
		}
		add(&chars, char)
		add(&ents, corp)
		add(&ents, alliance)
	}
	for _, km := range kms {
		party(km.Victim.CharacterID, km.Victim.CorporationID, km.Victim.AllianceID, km.Time)
		for _, a := range km.Attackers {
			party(a.CharacterID, a.CorporationID, a.AllianceID, km.Time)
		}
	}

	knownChars, err := f.st.CharacterNames(ctx, chars)
	if err != nil {
		slog.Warn("feed names: cached characters", "err", err)
		return
	}
	knownEnts, err := f.st.EntityNames(ctx, ents)
	if err != nil {
		slog.Warn("feed names: cached corporations and alliances", "err", err)
		return
	}
	f.mu.Lock()
	for id, until := range f.bad {
		if !now.Before(until) {
			delete(f.bad, id)
		}
	}
	var missing []int64
	for _, list := range []struct {
		ids   []int64
		known map[int64]string
	}{{chars, knownChars}, {ents, knownEnts}} {
		for _, id := range list.ids {
			if _, ok := list.known[id]; ok {
				continue
			}
			if _, ok := f.bad[id]; ok {
				continue
			}
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		f.mu.Unlock()
		return
	}
	// Like the affiliation refresh, leave a low error budget to scans.
	remain, budgetKnown := f.c.ErrorBudget()
	if f.c.Paused() || (budgetKnown && remain < refreshErrorFloor) {
		f.status.Skipped++
		f.mu.Unlock()
		return
	}
	f.status.Lookups++
	f.status.LastLookup = now
	f.mu.Unlock()

	got, invalid, err := f.c.ResolveIDs(ctx, missing)

	// Save what came back, even from a lookup that failed part-way.
	var newChars []store.Character
	var newEnts []store.Entity
	for id, n := range got {
		if n.Name == "" {
			continue
		}
		switch n.Category {
		case "character":
			a := affs[id]
			newChars = append(newChars, store.Character{ID: id, Name: n.Name, CorporationID: a.corp, AllianceID: a.alliance, AffiliationCheckedAt: a.at})
		case "corporation", "alliance":
			newEnts = append(newEnts, store.Entity{ID: id, Name: n.Name, Kind: n.Category})
		}
	}
	saved := 0
	if serr := f.st.AddCharacters(ctx, newChars); serr != nil {
		slog.Warn("feed names: save characters", "err", serr)
	} else {
		saved += len(newChars)
	}
	if serr := f.st.SaveEntities(ctx, newEnts); serr != nil {
		slog.Warn("feed names: save corporations and alliances", "err", serr)
	} else {
		saved += len(newEnts)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.status.Saved += saved
	f.status.Invalid += len(invalid)
	for _, id := range invalid {
		f.bad[id] = now.Add(badIDTTL)
	}
	switch {
	case errors.Is(err, ErrPaused):
		f.status.Skipped++
	case err != nil:
		f.status.Failures++
		f.status.LastError = err.Error()
		slog.Warn("feed names: lookup", "err", err, "ids", len(missing))
	}
}
