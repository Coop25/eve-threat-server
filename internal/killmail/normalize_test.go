package killmail

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"
)

type fakeStatic struct {
	sec      float64
	secOK    bool
	group    int32
	category int32
}

func (f fakeStatic) SystemSecurity(int32) (float64, bool) { return f.sec, f.secOK }
func (f fakeStatic) ShipGroup(int32) (int32, bool)        { return f.group, f.group != 0 }
func (f fakeStatic) ShipCategory(int32) (int32, bool)     { return f.category, f.category != 0 }

func TestFromLiveFixture(t *testing.T) {
	raw, err := os.ReadFile("testdata/live_envelope.json")
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		ESI json.RawMessage `json:"esi"`
		ZKB json.RawMessage `json:"zkb"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	km, err := FromLive(env.ESI, env.ZKB)
	if err != nil {
		t.Fatal(err)
	}
	if km.ID != 140485350 || km.AttackerCount != 107 || km.LabelSource != SourceLive {
		t.Fatalf("km = %+v", km)
	}
	if !slices.Contains(km.Labels, "loc:nullsec") || !slices.Contains(km.Labels, "pvp") {
		t.Fatalf("labels = %v", km.Labels)
	}
	if km.Hash == "" || km.TotalValue == 0 || km.SystemID == 0 || km.Victim.CharacterID == 0 || km.Time.IsZero() {
		t.Fatalf("missing fields: %+v", km)
	}
	if len(km.Attackers) == 0 {
		t.Fatal("no attackers")
	}
	for _, a := range km.Attackers {
		if a.CharacterID == 0 {
			t.Fatal("attacker without character id")
		}
	}
}

func TestFromLiveKeepsPlayersOnly(t *testing.T) {
	esi := json.RawMessage(`{"killmail_id":5,"killmail_time":"2026-01-05T12:00:00Z","solar_system_id":1,
	 "victim":{},"attackers":[{"character_id":9,"final_blow":true},{"corporation_id":1000125}]}`)
	km, err := FromLive(esi, json.RawMessage(`{"hash":"h","npc":false,"solo":true,"awox":false,"totalValue":2.5,"labels":["x"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if km.AttackerCount != 2 || len(km.Attackers) != 1 || !km.Solo || km.TotalValue != 2.5 || km.Hash != "h" {
		t.Fatalf("km = %+v", km)
	}
}

func TestFromLiveRejectsBadInput(t *testing.T) {
	if _, err := FromLive(json.RawMessage(`{}`), json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected error for empty esi")
	}
	if _, err := FromLive(json.RawMessage(`nope`), json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected error for bad json")
	}
}

func archiveDay(t *testing.T) []json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile("testdata/archive_day_small.json")
	if err != nil {
		t.Fatal(err)
	}
	var day []json.RawMessage
	if err := json.Unmarshal(raw, &day); err != nil {
		t.Fatal(err)
	}
	return day
}

func TestFromArchiveLocAndCat(t *testing.T) {
	day := archiveDay(t)
	km, err := FromArchive(day[0], fakeStatic{sec: 0.9, secOK: true, category: 6})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"loc:highsec", "cat:6", "solo", "#:1", "pvp"} {
		if !slices.Contains(km.Labels, want) {
			t.Errorf("labels %v missing %q", km.Labels, want)
		}
	}
	if km.LabelSource != SourceArchive || !km.Solo || km.Hash != "" || km.ID != 1001 {
		t.Fatalf("km = %+v", km)
	}
	if km.Time != time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC) {
		t.Fatalf("time = %v", km.Time)
	}
}

func TestArchiveLocClasses(t *testing.T) {
	cases := []struct {
		sec  float64
		sys  int32
		want string
	}{{0.3, 1, "loc:lowsec"}, {-0.5, 1, "loc:nullsec"}, {0, 31000005, "loc:w-space"}}
	for _, c := range cases {
		got := ArchiveLabels(Killmail{SystemID: c.sys, AttackerCount: 1}, fakeStatic{sec: c.sec, secOK: true})
		if !slices.Contains(got, c.want) {
			t.Errorf("sec %v: labels %v missing %q", c.sec, got, c.want)
		}
	}
	got := ArchiveLabels(Killmail{AttackerCount: 1}, fakeStatic{})
	for _, l := range got {
		if len(l) > 4 && l[:4] == "loc:" {
			t.Errorf("unknown system produced %q", l)
		}
	}
}

func players(n int) []Attacker {
	out := make([]Attacker, n)
	for i := range out {
		out[i] = Attacker{CharacterID: int64(i + 1)}
	}
	return out
}

func TestArchiveSoloAndGangBuckets(t *testing.T) {
	cases := []struct {
		name    string
		players int
		total   int
		want    []string
		absent  []string
	}{
		{"solo", 1, 1, []string{"solo", "#:1"}, []string{"#:2+"}},
		{"one player plus npc", 1, 2, []string{"#:2+"}, []string{"solo", "#:1"}},
		{"three", 3, 3, []string{"#:2+"}, []string{"solo", "#:5+"}},
		{"five", 5, 5, []string{"#:5+"}, []string{"#:2+"}},
		{"ten", 10, 10, []string{"#:10+"}, []string{"#:5+"}},
		{"twenty five", 25, 25, []string{"#:25+"}, []string{"#:10+"}},
		{"fifty", 50, 50, []string{"#:50+"}, []string{"#:25+"}},
		{"120", 120, 120, []string{"#:100+"}, []string{"#:50+"}},
		{"npc only", 0, 2, []string{"npc", "#:2+"}, []string{"pvp", "solo"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ArchiveLabels(Killmail{AttackerCount: c.total, Attackers: players(c.players)}, fakeStatic{})
			for _, w := range c.want {
				if !slices.Contains(got, w) {
					t.Errorf("labels %v missing %q", got, w)
				}
			}
			for _, a := range c.absent {
				if slices.Contains(got, a) {
					t.Errorf("labels %v should not have %q", got, a)
				}
			}
		})
	}
}

func TestArchivePadding(t *testing.T) {
	km := Killmail{AttackerCount: 1, Attackers: players(1), Victim: Victim{ShipTypeID: 670}}
	if got := ArchiveLabels(km, fakeStatic{group: 31}); !slices.Contains(got, "padding") {
		t.Fatalf("labels = %v", got)
	}
	if got := ArchiveLabels(km, fakeStatic{group: 463}); slices.Contains(got, "padding") {
		t.Fatalf("labels = %v", got)
	}
}

func TestConcordVictim(t *testing.T) {
	day := archiveDay(t)
	id, at, ok := ConcordVictim(day[1])
	if !ok || id != 12 || !at.Equal(time.Date(2026, 1, 5, 12, 2, 0, 0, time.UTC)) {
		t.Fatalf("got %d %v %v", id, at, ok)
	}
	if _, _, ok := ConcordVictim(day[0]); ok {
		t.Fatal("no concord attacker should not match")
	}
	if _, _, ok := ConcordVictim(day[2]); ok {
		t.Fatal("victim without character should not match")
	}
	if _, _, ok := ConcordVictim(json.RawMessage(`bad`)); ok {
		t.Fatal("bad json should not match")
	}
}

func TestFromLiveRejectsDegenerateZKB(t *testing.T) {
	esi := json.RawMessage(`{"killmail_id":5,"killmail_time":"2026-01-05T12:00:00Z","solar_system_id":1,"victim":{},"attackers":[]}`)
	for name, zkb := range map[string]string{
		"nil":          ``,
		"null":         `null`,
		"empty object": `{}`,
		"no hash":      `{"labels":["pvp"]}`,
		"empty hash":   `{"hash":"","labels":["pvp"]}`,
		"no labels":    `{"hash":"h"}`,
		"null labels":  `{"hash":"h","labels":null}`,
	} {
		t.Run(name, func(t *testing.T) {
			if km, err := FromLive(esi, json.RawMessage(zkb)); err == nil {
				t.Fatalf("expected error, got %+v", km)
			}
		})
	}
	km, err := FromLive(esi, json.RawMessage(`{"hash":"h","labels":[]}`))
	if err != nil || km.LabelSource != SourceLive {
		t.Fatalf("empty labels array should be accepted: %+v %v", km, err)
	}
}

func TestFromLiveMarksConcordLosses(t *testing.T) {
	zkb := json.RawMessage(`{"hash":"h","labels":["npc"]}`)
	for name, tc := range map[string]struct {
		victim, corp int64
		want         bool
	}{
		"a capsuleer killed by CONCORD": {7, ConcordCorpID, true},
		"killed by somebody else":       {7, 5, false},
		"no capsuleer":                  {0, ConcordCorpID, false},
	} {
		esi := fmt.Sprintf(`{"killmail_id":1,"killmail_time":"2026-12-11T10:00:00Z","solar_system_id":30000142,"victim":{"character_id":%d,"ship_type_id":4310},"attackers":[{"corporation_id":%d}]}`, tc.victim, tc.corp)
		km, err := FromLive(json.RawMessage(esi), zkb)
		if err != nil || km.Concord != tc.want {
			t.Errorf("%s: concord %v err %v", name, km.Concord, err)
		}
	}
}
