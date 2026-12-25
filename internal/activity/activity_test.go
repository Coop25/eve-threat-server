package activity

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

var now = time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)

// kill is a lowsec frigate killed by one capsuleer.
func kill(id int64, system int32, age time.Duration) store.ActivityKill {
	return store.ActivityKill{ID: id, SystemID: system, Time: now.Add(-age),
		VictimShipType: 587, VictimShipGroup: 25, VictimCategory: threat.ShipCategory, VictimShipName: "Rifter",
		AttackerCount: 1, Capsuleers: 1}
}

func TestSummarize(t *testing.T) {
	const busy, quiet, unknown = int32(31000005), int32(30000142), int32(39999999)
	at := func(id int64, age time.Duration, capsuleers int) store.ActivityKill {
		k := kill(id, busy, age)
		k.Capsuleers = capsuleers
		return k
	}
	pod := at(1, time.Minute, 0)
	pod.VictimShipGroup = threat.CapsuleGroup
	deployable := at(2, 2*time.Minute, 1)
	deployable.VictimCategory = threat.DeployableCategory
	structure := at(4, 5*time.Hour, 0)
	structure.VictimCategory = threat.StructureCategory
	unclassified := at(5, 3*24*time.Hour, 16)
	unclassified.VictimShipGroup, unclassified.VictimCategory, unclassified.VictimShipName = 0, 0, ""
	newest := at(3, 30*time.Minute, 1)
	newest.FinalCorpID, newest.FinalAllianceID = 11, 22
	// Newest first, as the store gives them.
	snap := store.ActivitySnapshot{
		Kills: []store.ActivityKill{pod, deployable, newest, structure,
			unclassified, at(6, 4*24*time.Hour, 5), at(7, 4*24*time.Hour, 6), at(8, 5*24*time.Hour, 15), at(9, 6*24*time.Hour, 1)},
		Security: map[int32]float64{busy: -1, quiet: 0.9},
	}

	got := Summarize(snap, []int32{busy, quiet, unknown}, now)
	if len(got) != 3 || got[0].SystemID != busy || got[1].SystemID != quiet || got[2].SystemID != unknown {
		t.Fatalf("systems: %+v", got)
	}
	if !got[0].Known || !got[1].Known || got[2].Known {
		t.Errorf("known: %v %v %v", got[0].Known, got[1].Known, got[2].Known)
	}

	b := got[0]
	want := Windows{Last1h: Count{Ships: 1, Pods: 1}, Last24h: Count{Ships: 1, Pods: 1}, Last7d: Count{Ships: 6, Pods: 1}}
	if b.Kills != want {
		t.Errorf("kills = %+v, want %+v", b.Kills, want)
	}
	if c := (Categories{Structure: 1, Unclassified: 1, Other: 5}); b.Categories != c {
		t.Errorf("categories = %+v, want %+v", b.Categories, c)
	}
	// 1 and 1 solo, 5 small, 6 and 15 medium, 16 large; the structure has none.
	if g := (GangSizes{Solo: 2, Small: 1, Medium: 2, Large: 1}); b.GangSizes != g {
		t.Errorf("gang sizes = %+v, want %+v", b.GangSizes, g)
	}
	var hours [24]int
	hours[19], hours[15], hours[20] = 1, 1, 5
	if b.KillsByHour != hours {
		t.Errorf("hours = %v, want %v", b.KillsByHour, hours)
	}
	if b.LastKillAt == nil || !b.LastKillAt.Equal(pod.Time) {
		t.Errorf("last kill = %v, want the pod's %v", b.LastKillAt, pod.Time)
	}
	var ids []int64
	for _, r := range b.Recent {
		ids = append(ids, r.KillmailID)
	}
	if !reflect.DeepEqual(ids, []int64{3, 4, 5, 6, 7}) {
		t.Errorf("recent = %v", ids)
	}
	first := Recent{KillmailID: 3, At: newest.Time, VictimShipTypeID: 587, VictimShipName: "Rifter",
		AttackerCount: 1, AttackerCorpID: 11, AttackerAllianceID: 22, Category: "other"}
	if len(b.Recent) > 0 && b.Recent[0] != first {
		t.Errorf("recent[0] = %+v, want %+v", b.Recent[0], first)
	}

	out, err := json.Marshal(got[1])
	if err != nil {
		t.Fatal(err)
	}
	const zero = `{"ships":0,"pods":0}`
	wantJSON := `{"system_id":30000142,"known":true,` +
		`"kills":{"last_1h":` + zero + `,"last_24h":` + zero + `,"last_7d":` + zero + `},` +
		`"categories":{"hunter":0,"pve_victim":0,"fleet":0,"gank":0,"structure":0,"other":0,"unclassified":0},` +
		`"gang_sizes":{"solo":0,"small":0,"medium":0,"large":0},"last_kill_at":null,` +
		`"kills_by_hour":[` + strings.Repeat("0,", 23) + `0],"top_attacker_ships":[],"recent_kills":[]}`
	if string(out) != wantJSON {
		t.Errorf("quiet system:\n%s\nwant\n%s", out, wantJSON)
	}
}

// Every fact a kill's category depends on has to reach SystemKillCategory: each
// kill here changes category, or gang size, when one of them is lost, wrong or
// swapped with another.
func TestSummarizeCategories(t *testing.T) {
	const highsec, lowsec, wormhole = int32(30000142), int32(30002813), int32(31000005)
	const barge, stealthBomber = int32(463), int32(834)
	security := map[int32]float64{highsec: 0.9, lowsec: 0.3, wormhole: -0.99}
	ship := Count{Ships: 1}
	hunted := func(k *store.ActivityKill) { k.AttackerGroups = []int32{25, stealthBomber} }
	catalyst := func(k *store.ActivityKill) {
		k.VictimShipType, k.VictimShipGroup = 16240, 420
		hunted(k)
	}
	victim := func(category int32) func(*store.ActivityKill) {
		return func(k *store.ActivityKill) { k.VictimCategory = category }
	}
	for _, c := range []struct {
		name                  string
		system                int32
		attackers, capsuleers int
		change                func(*store.ActivityKill)
		want                  Categories
		gang                  GangSizes
		count                 Count
	}{
		{"gank", highsec, 3, 2, func(k *store.ActivityKill) { k.Ganked = true }, Categories{Gank: 1}, GangSizes{Small: 1}, ship},
		{"fleet of 50, 5 of them capsuleers", lowsec, 50, 5, nil, Categories{Fleet: 1}, GangSizes{Small: 1}, ship},
		{"49 attackers", lowsec, 49, 48, nil, Categories{Other: 1}, GangSizes{Large: 1}, ship},
		{"gank ship in highsec", highsec, 2, 1, catalyst, Categories{Other: 1}, GangSizes{Solo: 1}, ship},
		{"gank ship in lowsec", lowsec, 2, 1, catalyst, Categories{Hunter: 1}, GangSizes{Solo: 1}, ship},
		{"barge killed by 9", wormhole, 9, 1, func(k *store.ActivityKill) { k.VictimShipGroup = barge }, Categories{PvEVictim: 1}, GangSizes{Solo: 1}, ship},
		{"barge killed by 10, 9 of them capsuleers", wormhole, 10, 9, func(k *store.ActivityKill) { k.VictimShipGroup = barge }, Categories{Other: 1}, GangSizes{Medium: 1}, ship},
		{"hunter", wormhole, 2, 2, hunted, Categories{Hunter: 1}, GangSizes{Small: 1}, ship},
		{"citadel", lowsec, 60, 60, victim(threat.StructureCategory), Categories{Structure: 1}, GangSizes{Large: 1}, Count{}},
		{"customs office", lowsec, 60, 60, victim(threat.OrbitalCategory), Categories{Structure: 1}, GangSizes{Large: 1}, Count{}},
		{"starbase", lowsec, 6, 6, victim(threat.StarbaseCategory), Categories{Structure: 1}, GangSizes{Medium: 1}, Count{}},
		{"sovereignty structure", lowsec, 6, 6, victim(threat.SovereigntyCategory), Categories{Structure: 1}, GangSizes{Medium: 1}, Count{}},
		{"unknown type", highsec, 60, 1, func(k *store.ActivityKill) { k.VictimShipGroup, k.VictimCategory, k.Ganked = 0, 0, true },
			Categories{Unclassified: 1}, GangSizes{Solo: 1}, ship},
		{"other", lowsec, 1, 1, nil, Categories{Other: 1}, GangSizes{Solo: 1}, ship},
	} {
		k := kill(1, c.system, time.Hour)
		k.AttackerCount, k.Capsuleers = c.attackers, c.capsuleers
		if c.change != nil {
			c.change(&k)
		}
		got := Summarize(store.ActivitySnapshot{Kills: []store.ActivityKill{k}, Security: security}, []int32{c.system}, now)[0]
		if got.Categories != c.want || got.GangSizes != c.gang {
			t.Errorf("%s: %+v %+v, want %+v %+v", c.name, got.Categories, got.GangSizes, c.want, c.gang)
		}
		if n := got.Kills.Last7d; n != c.count {
			t.Errorf("%s: counted as %+v", c.name, n)
		}
	}
}

func TestSummarizeEdges(t *testing.T) {
	const sys = int32(30000142)
	// Exactly on a boundary is inside it; slightly ahead of now is now.
	snap := store.ActivitySnapshot{
		Kills: []store.ActivityKill{kill(1, sys, -30*time.Second), kill(2, sys, time.Hour),
			kill(3, sys, 24*time.Hour), kill(4, sys, 7*24*time.Hour)},
		Security: map[int32]float64{sys: 0.9},
	}
	want := Windows{Last1h: Count{Ships: 2}, Last24h: Count{Ships: 3}, Last7d: Count{Ships: 4}}
	if got := Summarize(snap, []int32{sys}, now)[0].Kills; got != want {
		t.Errorf("kills = %+v, want %+v", got, want)
	}

	// Times come out in UTC and whole seconds.
	k := kill(5, sys, 0)
	k.Time = now.Add(500 * time.Millisecond).In(time.FixedZone("x", 3600))
	got := Summarize(store.ActivitySnapshot{Kills: []store.ActivityKill{k}}, []int32{sys}, now)[0]
	out, err := json.Marshal([]any{got.LastKillAt, got.Recent[0].At})
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `["2026-12-23T20:00:00Z","2026-12-23T20:00:00Z"]` || got.KillsByHour[20] != 1 {
		t.Errorf("times = %s, hours = %v", out, got.KillsByHour)
	}

	if got := Summarize(snap, nil, now); got == nil {
		t.Error("no systems must encode as [], not null")
	}
}

func TestTopAttackerShips(t *testing.T) {
	const sys = int32(30000142)
	flew := func(id int64, groups ...int32) store.ActivityKill {
		k := kill(id, sys, time.Duration(id)*time.Minute)
		k.AttackerGroups = groups
		return k
	}
	pod := flew(4, 6)
	pod.VictimShipGroup = threat.CapsuleGroup
	deployable := flew(5, 6)
	deployable.VictimCategory = threat.DeployableCategory
	structure := flew(3, 1)
	structure.VictimCategory = threat.StructureCategory
	snap := store.ActivitySnapshot{
		Kills:      []store.ActivityKill{flew(1, 1, 2, 3, 4, 5, 6), flew(2, 1, 2, 3), structure, pod, deployable},
		GroupNames: map[int32]string{1: "Zealot", 2: "Bomber", 3: "Assault", 4: "Frigate", 5: "Cruiser", 6: "Destroyer"},
	}
	ship := func(id int32, name string, count int) TopShip {
		return TopShip{Kind: "ship_group", ID: id, Name: name, Count: count}
	}
	want := []TopShip{ship(1, "Zealot", 3), ship(3, "Assault", 2), ship(2, "Bomber", 2), ship(5, "Cruiser", 1), ship(6, "Destroyer", 1)}
	if got := Summarize(snap, []int32{sys}, now)[0].TopAttackerShips; !reflect.DeepEqual(got, want) {
		t.Errorf("top = %+v, want %+v", got, want)
	}
	snap.Kills = []store.ActivityKill{pod}
	if got := Summarize(snap, []int32{sys}, now)[0].TopAttackerShips; got == nil || len(got) != 0 {
		t.Errorf("top with only a pod = %#v, want []", got)
	}
}

// TestActivityDocExample keeps the integration guide's example answer the same
// shape as the real one: no field missing, extra or renamed.
func TestActivityDocExample(t *testing.T) {
	doc, err := os.ReadFile("../../docs/activity-api.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, found := strings.Cut(string(doc), "<!-- example-response -->")
	example, _, ended := strings.Cut(rest, "<!-- /example-response -->")
	if !found || !ended {
		t.Fatal("the guide has no marked example response")
	}
	example = strings.TrimSpace(example)
	example = strings.TrimSuffix(strings.TrimPrefix(example, "```json"), "```")

	var resp Response
	dec := json.NewDecoder(strings.NewReader(example))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&resp); err != nil {
		t.Fatalf("decode the example: %v", err)
	}
	encoded, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	generic := func(b []byte) (v any) {
		t.Helper()
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		if err := dec.Decode(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if got, want := generic([]byte(example)), generic(encoded); !reflect.DeepEqual(got, want) {
		t.Errorf("the example is not what the server would send:\n%v\nwant\n%v", got, want)
	}
}
