// Package standings turns blue and watch list entries into the
// threat.Lists a viewer's cards are scored with.
package standings

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

// Source loads the server list and a user's personal list.
type Source interface {
	StandingsFor(ctx context.Context, userID string) ([]store.StandingEntry, error)
}

// maxCached is how many distinct list combinations the cache keeps before it
// starts over; pointers already handed out stay valid.
const maxCached = 128

// Cache hands out one *threat.Lists per distinct content, so viewers whose
// lists are equal share one pointer and so one scoring in the live hub. It
// is safe for concurrent use.
type Cache struct {
	src Source
	mu  sync.Mutex
	by  map[string]*threat.Lists
}

// NewCache builds a Cache over src.
func NewCache(src Source) *Cache {
	return &Cache{src: src, by: map[string]*threat.Lists{}}
}

// ListsFor returns the user's lists (the server list plus their own), or
// nil when both are empty.
func (c *Cache) ListsFor(ctx context.Context, userID string) (*threat.Lists, error) {
	entries, err := c.src.StandingsFor(ctx, userID)
	if err != nil {
		return nil, err
	}
	l := Build(entries)
	if l == nil {
		return nil, nil
	}
	k := key(l)
	c.mu.Lock()
	defer c.mu.Unlock()
	if got, ok := c.by[k]; ok {
		return got, nil
	}
	if len(c.by) >= maxCached {
		c.by = map[string]*threat.Lists{}
	}
	c.by[k] = l
	return l, nil
}

func (c *Cache) size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.by)
}

// Build turns entries into Lists; nil when there are none. For the same
// entity a server entry wins over a personal one.
func Build(entries []store.StandingEntry) *threat.Lists {
	if len(entries) == 0 {
		return nil
	}
	l := &threat.Lists{Characters: map[int64]threat.Mark{}, Corporations: map[int64]threat.Mark{}, Alliances: map[int64]threat.Mark{}}
	for _, e := range entries {
		var m map[int64]threat.Mark
		switch e.Kind {
		case "character":
			m = l.Characters
		case "corporation":
			m = l.Corporations
		case "alliance":
			m = l.Alliances
		default:
			continue
		}
		scope := "personal"
		if e.OwnerUserID == "" {
			scope = "server"
		}
		if cur, ok := m[e.EntityID]; ok && cur.Scope == "server" {
			continue
		}
		mk := threat.Mark{Standing: threat.Standing(e.Standing), Note: e.Note, Scope: scope, Kind: e.Kind}
		if mk.Standing == threat.StandingWatch {
			mk.Level = threat.Level(e.Level)
			if mk.Level != threat.LevelCaution {
				mk.Level = threat.LevelHigh
			}
		}
		m[e.EntityID] = mk
	}
	return l
}

// key is a digest of the lists' content. Every field is quoted, so no note
// can make two different lists look alike, and the digest keeps big lists
// from being held twice (once as maps, once as a key).
func key(l *threat.Lists) string {
	var parts []string
	for _, k := range []struct {
		kind string
		m    map[int64]threat.Mark
	}{{"c", l.Characters}, {"o", l.Corporations}, {"a", l.Alliances}} {
		for id, m := range k.m {
			parts = append(parts, k.kind+strconv.FormatInt(id, 10)+" "+strconv.Quote(string(m.Standing))+" "+
				strconv.Quote(string(m.Level))+" "+strconv.Quote(m.Scope)+" "+strconv.Quote(m.Note))
		}
	}
	sort.Strings(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:])
}
