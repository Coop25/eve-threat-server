package standings

import (
	"context"
	"testing"

	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

type fakeSource map[string][]store.StandingEntry

func (f fakeSource) StandingsFor(_ context.Context, userID string) ([]store.StandingEntry, error) {
	return f[userID], nil
}

func TestBuildServerWins(t *testing.T) {
	l := Build([]store.StandingEntry{
		{OwnerUserID: "u", Kind: "character", EntityID: 7, Standing: "blue"},
		{Kind: "character", EntityID: 7, Standing: "watch", Level: "caution", Note: "n"},
		{OwnerUserID: "u", Kind: "corporation", EntityID: 5, Standing: "watch", Level: "high"},
		{Kind: "alliance", EntityID: 9, Standing: "blue"},
	})
	if m := l.Characters[7]; m.Standing != threat.StandingWatch || m.Scope != "server" || m.Level != threat.LevelCaution || m.Note != "n" || m.Kind != "character" {
		t.Fatalf("character 7 = %+v, want the server watch", m)
	}
	if m := l.Corporations[5]; m.Scope != "personal" || m.Level != threat.LevelHigh || m.Kind != "corporation" {
		t.Fatalf("corp 5 = %+v", m)
	}
	if m := l.Alliances[9]; m.Standing != threat.StandingBlue || m.Kind != "alliance" {
		t.Fatalf("alliance 9 = %+v", m)
	}
}

func TestListsForInternsByContent(t *testing.T) {
	entry := func(note string) []store.StandingEntry {
		return []store.StandingEntry{{Kind: "character", EntityID: 7, Standing: "watch", Level: "high", Note: note}}
	}
	c := NewCache(fakeSource{"a": entry("x"), "b": entry("x"), "c": entry("y")})
	ctx := context.Background()
	a, _ := c.ListsFor(ctx, "a")
	b, _ := c.ListsFor(ctx, "b")
	cc, _ := c.ListsFor(ctx, "c")
	if a == nil || a != b {
		t.Fatalf("equal lists got different pointers: %p %p", a, b)
	}
	if cc == a {
		t.Fatal("different notes share a pointer")
	}
}

func TestListsForEmptyIsNil(t *testing.T) {
	c := NewCache(fakeSource{})
	if l, err := c.ListsFor(context.Background(), "nobody"); l != nil || err != nil {
		t.Fatalf("empty = %v, %v; want nil", l, err)
	}
}

func TestCacheIsBounded(t *testing.T) {
	src := fakeSource{}
	for i := 0; i < maxCached+10; i++ {
		u := string(rune('A' + i%26)) + string(rune('a'+i/26%26)) + string(rune('0'+i/676))
		src[u] = []store.StandingEntry{{Kind: "character", EntityID: int64(i + 1), Standing: "blue"}}
	}
	c := NewCache(src)
	for u := range src {
		if _, err := c.ListsFor(context.Background(), u); err != nil {
			t.Fatal(err)
		}
	}
	if n := c.size(); n > maxCached {
		t.Fatalf("cache holds %d, want at most %d", n, maxCached)
	}
}
