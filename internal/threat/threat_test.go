package threat

import (
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

const day = 24 * time.Hour

// kill builds a solo nullsec kill age ago on a victim of group victimGroup.
func kill(age time.Duration, victimGroup int32, jumps int, labels ...string) KillFact {
	if len(labels) == 0 {
		labels = []string{"solo", "#:1"}
	}
	return KillFact{
		Time:            testNow.Add(-age),
		JumpsAway:       jumps,
		Space:           Nullsec,
		Labels:          labels,
		AttackerCount:   1,
		VictimShipGroup: victimGroup,
		VictimCategory:  6,
	}
}

func pilot(id int64, name string, kills ...KillFact) PilotInput {
	return PilotInput{CharacterID: id, Name: name, Resolved: true, Kills: kills}
}

func ctxIn(space Space) Context { return Context{Now: testNow, Space: space} }

// soloBargeHunter has 4 solo kills on Mining Barges in the last 2 days,
// 1 jump away.
func soloBargeHunter() PilotInput {
	return pilot(1, "Hunter", kill(2*time.Hour, 463, 1), kill(10*time.Hour, 463, 1),
		kill(30*time.Hour, 463, 1), kill(40*time.Hour, 463, 1))
}

// highsecGanker has 1 ganked kill in highsec in a Catalyst.
func highsecGanker() PilotInput {
	k := kill(5*time.Hour, 28, 2, "ganked", "#:5+", "loc:highsec")
	k.Space = Highsec
	k.AttackerCount = 6
	k.AttackerShipType = 16240
	k.AttackerShipGroup = 420
	return pilot(2, "Ganker", k)
}

var verdictRank = map[VerdictLevel]int{VerdictUnknown: 0, VerdictQuiet: 1, VerdictCaution: 2, VerdictDanger: 3}

func TestFleetKillsBarelyCount(t *testing.T) {
	var kills []KillFact
	for i := 0; i < 200; i++ {
		k := kill(10*day, 463, -1, "#:100+")
		k.AttackerCount = 150
		kills = append(kills, k)
	}
	r := Evaluate([]PilotInput{pilot(1, "Blob", kills...)}, ctxIn(Nullsec), DefaultSettings())
	p := r.Pilots[0]
	if p.Hunter || p.Level != LevelLow {
		t.Fatalf("fleet pilot = hunter %v level %s, want not hunter, low", p.Hunter, p.Level)
	}
	if p.Kills != 200 {
		t.Fatalf("Kills = %d, want 200", p.Kills)
	}
	if r.Verdict.Level != VerdictQuiet {
		t.Fatalf("verdict = %s, want quiet", r.Verdict.Level)
	}
}

func TestHuntingKillsCounted(t *testing.T) {
	r := Evaluate([]PilotInput{soloBargeHunter()}, ctxIn(Nullsec), DefaultSettings())
	if got := r.Pilots[0].HuntingKills; got != 4 {
		t.Fatalf("HuntingKills = %d, want 4", got)
	}
	var kills []KillFact
	for i := 0; i < 200; i++ {
		k := kill(10*day, 463, -1, "#:100+")
		k.AttackerCount = 150
		kills = append(kills, k)
	}
	r = Evaluate([]PilotInput{pilot(1, "Blob", kills...)}, ctxIn(Nullsec), DefaultSettings())
	if got := r.Pilots[0].HuntingKills; got != 0 {
		t.Fatalf("fleet HuntingKills = %d, want 0", got)
	}
}

func TestSoloPvEHunterIsDanger(t *testing.T) {
	r := Evaluate([]PilotInput{soloBargeHunter()}, ctxIn(Nullsec), DefaultSettings())
	p := r.Pilots[0]
	if !p.Hunter || p.Level != LevelHigh {
		t.Fatalf("hunter %v level %s, want hunter high", p.Hunter, p.Level)
	}
	if r.Verdict.Level != VerdictDanger {
		t.Fatalf("verdict = %s, want danger", r.Verdict.Level)
	}
	if len(p.Reasons) == 0 || !strings.Contains(p.Reasons[0], "Mining Barge") {
		t.Fatalf("Reasons = %q, want first to mention Mining Barge", p.Reasons)
	}
	if want := "solo kills on 4 Mining Barges in the last 2 days, 1 jump away"; p.Reasons[0] != want {
		t.Fatalf("Reasons[0] = %q, want %q", p.Reasons[0], want)
	}
	if r.Verdict.Headline != "Danger: 1 likely hunter" {
		t.Fatalf("headline = %q", r.Verdict.Headline)
	}
	if len(r.Verdict.Driving) != 1 || r.Verdict.Driving[0] != 1 {
		t.Fatalf("Driving = %v", r.Verdict.Driving)
	}
	if len(r.Verdict.Reasons) == 0 || !strings.HasPrefix(r.Verdict.Reasons[0], "Hunter: solo kills on 4") {
		t.Fatalf("verdict reasons = %q", r.Verdict.Reasons)
	}
	if p.LastKill == nil || !p.LastKill.Equal(testNow.Add(-2*time.Hour)) {
		t.Fatalf("LastKill = %v", p.LastKill)
	}
}

func TestDangerHeadlineCountsHunters(t *testing.T) {
	a, b := soloBargeHunter(), soloBargeHunter()
	b.CharacterID, b.Name = 7, "Other"
	r := Evaluate([]PilotInput{a, b}, ctxIn(Lowsec), DefaultSettings())
	if r.Verdict.Headline != "Danger: 2 likely hunters" {
		t.Fatalf("headline = %q", r.Verdict.Headline)
	}
}

func TestHunterHullCounts(t *testing.T) {
	var kills []KillFact
	for i := 0; i < 3; i++ {
		k := kill(time.Duration(i+3)*day, 26, -1, "#:2+")
		k.AttackerCount = 3
		k.AttackerShipGroup = 834
		kills = append(kills, k)
	}
	r := Evaluate([]PilotInput{pilot(1, "Bomber", kills...)}, ctxIn(Nullsec), DefaultSettings())
	p := r.Pilots[0]
	if !p.Hunter || p.Level != LevelHigh {
		t.Fatalf("hunter %v level %s, want hunter high", p.Hunter, p.Level)
	}
	if !strings.Contains(strings.Join(p.Reasons, "|"), "3 kills in Stealth Bombers") {
		t.Fatalf("Reasons = %q", p.Reasons)
	}
}

func TestHighsecGanker(t *testing.T) {
	r := Evaluate([]PilotInput{highsecGanker()}, ctxIn(Highsec), DefaultSettings())
	p := r.Pilots[0]
	if !p.Ganker || p.Ganks != 1 || p.Level != LevelHigh {
		t.Fatalf("ganker %v ganks %d level %s", p.Ganker, p.Ganks, p.Level)
	}
	if r.Verdict.Level != VerdictDanger || !strings.Contains(r.Verdict.Headline, "gankers") {
		t.Fatalf("verdict %s %q", r.Verdict.Level, r.Verdict.Headline)
	}
	if r.Verdict.Headline != "Danger: gankers in local" {
		t.Fatalf("headline = %q", r.Verdict.Headline)
	}
}

func TestGankHullKillsMakeGanker(t *testing.T) {
	var kills []KillFact
	for i := 0; i < 2; i++ {
		k := kill(day, 463, 3, "#:5+")
		k.Space = Highsec
		k.AttackerCount = 6
		k.AttackerShipGroup = 1201
		kills = append(kills, k)
	}
	r := Evaluate([]PilotInput{pilot(1, "Brutix", kills...)}, ctxIn(Highsec), DefaultSettings())
	if !r.Pilots[0].Ganker || r.Verdict.Level != VerdictDanger {
		t.Fatalf("ganker %v verdict %s", r.Pilots[0].Ganker, r.Verdict.Level)
	}
	if got := r.Pilots[0].GankHullKills; got != 2 {
		t.Fatalf("GankHullKills = %d, want 2", got)
	}
	if got := r.Pilots[0].Ganks; got != 0 {
		t.Fatalf("Ganks = %d, want 0 (flagged by gank hulls alone)", got)
	}
}

func TestHighsecHunterWithoutGanksIsLessSevere(t *testing.T) {
	r := Evaluate([]PilotInput{soloBargeHunter()}, ctxIn(Highsec), DefaultSettings())
	if verdictRank[r.Verdict.Level] > verdictRank[VerdictCaution] {
		t.Fatalf("verdict = %s, want at most caution", r.Verdict.Level)
	}
	if r.Pilots[0].Level == LevelHigh {
		t.Fatalf("pilot level = high in highsec without ganks")
	}
}

func TestUnknownSpaceTakesWorse(t *testing.T) {
	cases := []struct {
		name string
		p    PilotInput
	}{
		{"ganker", highsecGanker()},
		{"hunter", soloBargeHunter()},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Evaluate([]PilotInput{c.p}, ctxIn(UnknownSpace), DefaultSettings())
			if r.Verdict.Level != VerdictDanger || r.Pilots[0].Level != LevelHigh {
				t.Fatalf("verdict %s pilot %s, want danger/high", r.Verdict.Level, r.Pilots[0].Level)
			}
		})
	}
}

func TestWormholeHunter(t *testing.T) {
	p := soloBargeHunter()
	for i := range p.Kills {
		p.Kills[i].Space = Wormhole
	}
	r := Evaluate([]PilotInput{p}, ctxIn(Wormhole), DefaultSettings())
	if r.Verdict.Level != VerdictDanger || !r.Pilots[0].Hunter {
		t.Fatalf("verdict %s hunter %v", r.Verdict.Level, r.Pilots[0].Hunter)
	}
	s := DefaultSettings()
	s.SpaceFilter = "nullsec"
	r = Evaluate([]PilotInput{p}, ctxIn(Wormhole), s)
	if r.Pilots[0].Kills != 0 || r.Verdict.Level != VerdictQuiet {
		t.Fatalf("nullsec filter on wormhole kills: kills %d verdict %s", r.Pilots[0].Kills, r.Verdict.Level)
	}
}

func TestWindowExcludesOldKills(t *testing.T) {
	r := Evaluate([]PilotInput{pilot(1, "Old", kill(100*day, 463, 0))}, ctxIn(Nullsec), DefaultSettings())
	p := r.Pilots[0]
	if p.Kills != 0 || p.LastKill != nil || p.Level != LevelLow {
		t.Fatalf("kills %d last %v level %s, want 0 nil low", p.Kills, p.LastKill, p.Level)
	}
	r = Evaluate([]PilotInput{pilot(1, "Recent", kill(89*day, 463, 0))}, ctxIn(Nullsec), DefaultSettings())
	if r.Pilots[0].Kills != 1 {
		t.Fatalf("kill inside window: Kills = %d", r.Pilots[0].Kills)
	}
}

func TestFiltersStructuresDeployablesPadding(t *testing.T) {
	structure := kill(day, 1657, -1)
	structure.VictimCategory = StructureCategory
	deployable := kill(day, 361, -1)
	deployable.VictimCategory = DeployableCategory
	padding := kill(day, 31, -1, "solo", "#:1", "padding")
	ship := kill(day, 26, -1)
	lowsec := kill(day, 26, -1)
	lowsec.Space = Lowsec
	p := pilot(1, "Mixed", structure, deployable, padding, ship, lowsec)

	cases := []struct {
		name string
		mod  func(*Settings)
		want int
	}{
		{"all included", func(*Settings) {}, 5},
		{"no structures", func(s *Settings) { s.IncludeStructures = false }, 4},
		{"no deployables", func(s *Settings) { s.IncludeDeployables = false }, 4},
		{"no padding", func(s *Settings) { s.IncludePadding = false }, 4},
		{"none of them", func(s *Settings) {
			s.IncludeStructures, s.IncludeDeployables, s.IncludePadding = false, false, false
		}, 2},
		{"lowsec only", func(s *Settings) { s.SpaceFilter = "lowsec" }, 1},
		{"nullsec only", func(s *Settings) { s.SpaceFilter = "nullsec" }, 4},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := DefaultSettings()
			c.mod(&s)
			r := Evaluate([]PilotInput{p}, ctxIn(Nullsec), s)
			if got := r.Pilots[0].Kills; got != c.want {
				t.Fatalf("Kills = %d, want %d", got, c.want)
			}
		})
	}
}

func TestAllUnresolvedIsUnknown(t *testing.T) {
	r := Evaluate([]PilotInput{
		{CharacterID: 0, Name: "Nobody"},
		{CharacterID: 0, Name: "Ghost"},
	}, ctxIn(Nullsec), DefaultSettings())
	if r.Verdict.Level != VerdictUnknown || r.Verdict.Headline != "Unknown: no capsuleers resolved" {
		t.Fatalf("verdict %s %q", r.Verdict.Level, r.Verdict.Headline)
	}
	for _, p := range r.Pilots {
		if p.Level != LevelUnknown || p.Score != 0 {
			t.Fatalf("pilot %q level %s score %d", p.Name, p.Level, p.Score)
		}
	}
	r = Evaluate(nil, ctxIn(Nullsec), DefaultSettings())
	if r.Verdict.Level != VerdictUnknown {
		t.Fatalf("empty local verdict = %s", r.Verdict.Level)
	}
}

func TestCoverageHolesBlockQuiet(t *testing.T) {
	// A small hole only adds the warning: the room still reads quiet.
	ctx := ctxIn(Nullsec)
	ctx.CoverageHoles = true
	r := Evaluate([]PilotInput{pilot(1, "Clean")}, ctx, DefaultSettings())
	if r.Verdict.Level != VerdictQuiet || r.Verdict.Headline != "Looks quiet" {
		t.Fatalf("small hole: %s %q, want quiet", r.Verdict.Level, r.Verdict.Headline)
	}
	if r.Verdict.CoverageWarning != "History incomplete for this window. Kills may be missing" {
		t.Fatalf("warning = %q", r.Verdict.CoverageWarning)
	}
	// A serious hole (live feed behind, or much of the window missing) is caution.
	ctx.CoverageCaution = "Caution: live kill feed is behind"
	r = Evaluate([]PilotInput{pilot(1, "Clean")}, ctx, DefaultSettings())
	if r.Verdict.Level != VerdictCaution || r.Verdict.Headline != "Caution: live kill feed is behind" {
		t.Fatalf("serious hole: %s %q, want caution", r.Verdict.Level, r.Verdict.Headline)
	}
	r = Evaluate([]PilotInput{pilot(1, "Clean")}, ctxIn(Nullsec), DefaultSettings())
	if r.Verdict.Level != VerdictQuiet || r.Verdict.Headline != "Looks quiet" || r.Verdict.CoverageWarning != "" {
		t.Fatalf("no holes: %s %q %q", r.Verdict.Level, r.Verdict.Headline, r.Verdict.CoverageWarning)
	}
}

func TestGroupSignals(t *testing.T) {
	a := pilot(1, "A", kill(20*day, 26, -1))
	b := pilot(2, "B", kill(20*day, 26, -1))
	c := pilot(3, "C", kill(20*day, 26, -1))
	a.CorporationID, b.CorporationID, c.CorporationID = 100, 100, 200
	in := []PilotInput{a, b, c}

	r := Evaluate(in, ctxIn(Nullsec), DefaultSettings())
	if len(r.Groups) != 1 {
		t.Fatalf("Groups = %+v, want 1", r.Groups)
	}
	g := r.Groups[0]
	if g.Label != "possible fleet: 2 in same corp" || len(g.MemberIDs) != 2 || g.MemberIDs[0] != 1 || g.MemberIDs[1] != 2 {
		t.Fatalf("group = %+v", g)
	}

	ctx := ctxIn(Nullsec)
	ctx.EntityRecent = map[int64]EntityActivity{100: {Kills: 40}}
	r2 := Evaluate(in, ctx, DefaultSettings())
	if r2.Pilots[0].Score <= r.Pilots[0].Score || r2.Pilots[1].Score <= r.Pilots[1].Score {
		t.Fatalf("active corp did not raise scores: %d,%d -> %d,%d",
			r.Pilots[0].Score, r.Pilots[1].Score, r2.Pilots[0].Score, r2.Pilots[1].Score)
	}
	if r2.Pilots[2].Score != r.Pilots[2].Score {
		t.Fatalf("non-member score changed: %d -> %d", r.Pilots[2].Score, r2.Pilots[2].Score)
	}
}

func TestAllianceGroupNeedsThree(t *testing.T) {
	var in []PilotInput
	for i := int64(1); i <= 3; i++ {
		p := pilot(i, "P", kill(20*day, 26, -1))
		p.CorporationID = 100 + i
		p.AllianceID = 900
		in = append(in, p)
	}
	if r := Evaluate(in[:2], ctxIn(Nullsec), DefaultSettings()); len(r.Groups) != 0 {
		t.Fatalf("2 in alliance gave groups %+v", r.Groups)
	}
	r := Evaluate(in, ctxIn(Nullsec), DefaultSettings())
	if len(r.Groups) != 1 || r.Groups[0].Label != "possible fleet: 3 in same alliance" {
		t.Fatalf("Groups = %+v", r.Groups)
	}
}

// A legal highsec PvP kill 2 jumps away, 30 minutes ago: an anti-ganker
// shooting a criminal, not a gank.
func nearbyPvPer() PilotInput {
	k := kill(30*time.Minute, 1201, 2, "#:2+", "pvp", "loc:highsec")
	k.Space = Highsec
	k.AttackerCount = 2
	return pilot(3, "Evo", k)
}

func TestNearbyJumpsIsOffByDefault(t *testing.T) {
	if DefaultSettings().NearbyJumps != 0 {
		t.Fatalf("default NearbyJumps = %d, want 0 (off)", DefaultSettings().NearbyJumps)
	}
	r := Evaluate([]PilotInput{nearbyPvPer()}, ctxIn(Highsec), DefaultSettings())
	if got := r.Pilots[0].Level; got != LevelLow {
		t.Fatalf("off: level %s, want low", got)
	}
}

func TestNearbyJumpsMakesRecentNearbyKillsCaution(t *testing.T) {
	set := DefaultSettings()
	set.NearbyJumps = 3
	r := Evaluate([]PilotInput{nearbyPvPer()}, ctxIn(Highsec), set)
	if got := r.Pilots[0].Level; got != LevelCaution {
		t.Fatalf("within 3 jumps: level %s, want caution", got)
	}
	// The kill is 2 jumps away: a 1-jump radius does not reach it.
	set.NearbyJumps = 1
	r = Evaluate([]PilotInput{nearbyPvPer()}, ctxIn(Highsec), set)
	if got := r.Pilots[0].Level; got != LevelLow {
		t.Fatalf("within 1 jump: level %s, want low", got)
	}
}

func TestRecentNearbyHunterScoresHigher(t *testing.T) {
	set := DefaultSettings()
	set.NearbyJumps = 5
	for _, space := range []Space{Lowsec, Nullsec, Wormhole} {
		t.Run(string(space), func(t *testing.T) {
			near := soloBargeHunter()
			far := soloBargeHunter()
			far.CharacterID = 2
			for i := range far.Kills {
				far.Kills[i].Time = testNow.Add(-time.Duration(30+i) * day)
				far.Kills[i].JumpsAway = 15
			}
			r := Evaluate([]PilotInput{far, near}, ctxIn(space), set)
			f, n := r.Pilots[0], r.Pilots[1]
			if f.Level != LevelHigh || n.Level != LevelHigh {
				t.Fatalf("levels %s %s, want both high", f.Level, n.Level)
			}
			if n.Score <= f.Score {
				t.Fatalf("near score %d <= far score %d", n.Score, f.Score)
			}
			if d := r.Verdict.Driving; len(d) != 2 || d[0] != near.CharacterID {
				t.Fatalf("Driving = %v, want near pilot first", d)
			}
		})
	}
}

func TestReasonWording(t *testing.T) {
	cases := []struct {
		name  string
		kills []KillFact
		want  string
	}{
		{"one barge", []KillFact{kill(3*time.Hour, 463, 0)},
			"solo kill on 1 Mining Barge in the last 24 hours, in this system"},
		{"two exhumers", []KillFact{kill(3*time.Hour, 543, 2), kill(50*time.Hour, 543, 2)},
			"solo kills on 2 Exhumers in the last 3 days, 2 jumps away"},
		{"small gang freighter", []KillFact{kill(5*day, 513, -1, "#:2+")},
			"small-gang kill on 1 Freighter in the last 5 days"},
		{"mixed gang", []KillFact{kill(time.Hour, 28, 1), kill(time.Hour, 28, 4, "#:5+")},
			"solo and small-gang kills on 2 Haulers in the last 24 hours, closest 1 jump away"},
		{"pods", []KillFact{kill(3*time.Hour, CapsuleGroup, -1), kill(20*time.Hour, CapsuleGroup, -1)},
			"solo kills on 2 pods in the last 24 hours"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Evaluate([]PilotInput{pilot(1, "P", c.kills...)}, ctxIn(Nullsec), DefaultSettings())
			if got := r.Pilots[0].Reasons; len(got) == 0 || got[0] != c.want {
				t.Fatalf("Reasons = %q, want first %q", got, c.want)
			}
		})
	}
}

func TestReasonsCappedAtThree(t *testing.T) {
	p := pilot(1, "Busy", kill(day, 463, 1), kill(day, 543, 1), kill(day, 28, 1), kill(day, 513, 1), kill(day, 26, 1))
	r := Evaluate([]PilotInput{p}, ctxIn(Nullsec), DefaultSettings())
	if n := len(r.Pilots[0].Reasons); n != 3 {
		t.Fatalf("len(Reasons) = %d, want 3: %q", n, r.Pilots[0].Reasons)
	}
}

func TestLevelsAndScoresMonotonic(t *testing.T) {
	partial := pilot(3, "Partial", kill(20*day, 463, -1))
	quiet := pilot(4, "Quiet", kill(20*day, 26, -1))
	unresolved := PilotInput{CharacterID: 5, Name: "Unknown"}
	r := Evaluate([]PilotInput{soloBargeHunter(), partial, quiet, unresolved}, ctxIn(Nullsec), DefaultSettings())
	want := []Level{LevelHigh, LevelCaution, LevelLow, LevelUnknown}
	for i, p := range r.Pilots {
		if p.Level != want[i] {
			t.Fatalf("pilot %d level %s, want %s", i, p.Level, want[i])
		}
		if i > 0 && p.Score >= r.Pilots[i-1].Score {
			t.Fatalf("scores not decreasing with level: %d then %d", r.Pilots[i-1].Score, p.Score)
		}
		if p.Score < 0 || p.Score > 100 {
			t.Fatalf("score %d out of range", p.Score)
		}
	}
	if r.Pilots[3].Resolved {
		t.Fatal("unresolved pilot marked resolved")
	}
}

func TestCautionVerdict(t *testing.T) {
	r := Evaluate([]PilotInput{pilot(3, "Partial", kill(20*day, 463, -1)), pilot(4, "Quiet")}, ctxIn(Nullsec), DefaultSettings())
	if r.Verdict.Level != VerdictCaution || r.Verdict.Headline != "Caution: 1 capsuleer worth watching" {
		t.Fatalf("verdict %s %q", r.Verdict.Level, r.Verdict.Headline)
	}
	if len(r.Verdict.Driving) != 1 || r.Verdict.Driving[0] != 3 {
		t.Fatalf("Driving = %v", r.Verdict.Driving)
	}
}

func TestUnresolvedPilotsBlockQuiet(t *testing.T) {
	cases := []struct {
		name       string
		unresolved int
		headline   string
		reason     string
	}{
		{"one", 1, "Caution: 1 capsuleer not resolved", "1 capsuleer not resolved, no kill data for them"},
		{"nine", 9, "Caution: 9 capsuleers not resolved", "9 capsuleers not resolved, no kill data for them"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := []PilotInput{pilot(1, "Clean")}
			for i := 0; i < c.unresolved; i++ {
				in = append(in, PilotInput{Name: "Ghost"})
			}
			r := Evaluate(in, ctxIn(Nullsec), DefaultSettings())
			v := r.Verdict
			if v.Level != VerdictCaution || v.Headline != c.headline {
				t.Fatalf("verdict %s %q, want caution %q", v.Level, v.Headline, c.headline)
			}
			if len(v.Reasons) != 1 || v.Reasons[0] != c.reason {
				t.Fatalf("Reasons = %q, want [%q]", v.Reasons, c.reason)
			}
		})
	}
	r := Evaluate([]PilotInput{{Name: "Ghost"}, {Name: "Ghost2"}}, ctxIn(Nullsec), DefaultSettings())
	if r.Verdict.Level != VerdictUnknown {
		t.Fatalf("all unresolved verdict = %s, want unknown", r.Verdict.Level)
	}
}

func TestUnresolvedReasonAddedWhenRoom(t *testing.T) {
	// Danger with one reason: the unresolved count fits. Scanned in lowsec,
	// so the hunter's nullsec kills add no "like this system" reason.
	r := Evaluate([]PilotInput{soloBargeHunter(), {Name: "Ghost"}}, ctxIn(Lowsec), DefaultSettings())
	v := r.Verdict
	if v.Level != VerdictDanger || v.Headline != "Danger: 1 likely hunter" {
		t.Fatalf("verdict %s %q", v.Level, v.Headline)
	}
	if n := len(v.Reasons); n != 2 || v.Reasons[1] != "1 capsuleer not resolved, no kill data for them" {
		t.Fatalf("Reasons = %q", v.Reasons)
	}
	// Danger with three reasons already: no room.
	busy := pilot(3, "Busy", kill(day, 463, 1), kill(day, 543, 1), kill(day, 28, 1), kill(day, 513, 1))
	r = Evaluate([]PilotInput{busy, {Name: "Ghost"}}, ctxIn(Nullsec), DefaultSettings())
	if n := len(r.Verdict.Reasons); n != 3 {
		t.Fatalf("len(Reasons) = %d, want 3: %q", n, r.Verdict.Reasons)
	}
	for _, s := range r.Verdict.Reasons {
		if strings.Contains(s, "not resolved") {
			t.Fatalf("unresolved reason pushed past the cap: %q", r.Verdict.Reasons)
		}
	}
}

func TestEveryClassIDHasAName(t *testing.T) {
	ids := map[int32]bool{GankHullGroup: true}
	for _, set := range []map[int32]bool{PvETargetGroups, HunterHullGroups} {
		for id := range set {
			ids[id] = true
		}
	}
	for id := range ids {
		if n, ok := groupNames[id]; !ok || n.one == "" || n.many == "" {
			t.Errorf("group %d has no name", id)
		}
	}
	for id := range GankHullTypes {
		if n, ok := gankTypeNames[id]; !ok || n.one == "" || n.many == "" {
			t.Errorf("type %d has no name", id)
		}
	}
}

func TestUnnamedHullDoesNotPanic(t *testing.T) {
	saved := groupNames[834]
	delete(groupNames, 834)
	defer func() { groupNames[834] = saved }()
	k := kill(day, 26, -1)
	k.AttackerShipGroup = 834
	r := Evaluate([]PilotInput{pilot(1, "P", k)}, ctxIn(Nullsec), DefaultSettings())
	if got := r.Pilots[0].Reasons; len(got) == 0 || !strings.HasPrefix(got[0], "1 kill in a ship") {
		t.Fatalf("Reasons = %q", got)
	}
}

func TestRankOrder(t *testing.T) {
	// One order everywhere (the page uses the same): unknown is not safe.
	order := []VerdictLevel{VerdictQuiet, VerdictUnknown, VerdictCaution, VerdictDanger}
	for i := 1; i < len(order); i++ {
		if Rank(order[i]) <= Rank(order[i-1]) {
			t.Fatalf("Rank(%s)=%d not above Rank(%s)=%d", order[i], Rank(order[i]), order[i-1], Rank(order[i-1]))
		}
	}
}

// pod builds a solo kill on a capsule (group 29) of victim, age ago, in space.
func pod(age time.Duration, victim int64, space Space) KillFact {
	k := kill(age, CapsuleGroup, 1)
	k.Space = space
	k.VictimCharacterID = victim
	return k
}

// shipOf builds a solo kill on victim's ship of group, age ago, in space.
func shipOf(age time.Duration, group int32, victim int64, space Space) KillFact {
	k := kill(age, group, 1)
	k.Space = space
	k.VictimCharacterID = victim
	return k
}

func TestPodKillsCountAsHunting(t *testing.T) {
	// Three pods with no ship kill before them: a smartbomb camp or pods that
	// warped off. Each finishes a player, so each is a hunting kill.
	p := pilot(1, "Podder", pod(2*time.Hour, 11, Lowsec), pod(20*time.Hour, 12, Lowsec), pod(30*time.Hour, 13, Lowsec))
	r := Evaluate([]PilotInput{p}, ctxIn(Lowsec), DefaultSettings())
	got := r.Pilots[0]
	if got.HuntingKills != 3 || got.PodKills != 3 || !got.Hunter || got.Level != LevelHigh {
		t.Fatalf("pods: hunting %d pods %d hunter %v level %s, want 3/3/true/high", got.HuntingKills, got.PodKills, got.Hunter, got.Level)
	}
}

func TestPodAfterOwnShipKillIsOneKill(t *testing.T) {
	// Barge then its pilot's pod two minutes later: one hunting kill, not two.
	barge := shipOf(10*time.Hour+2*time.Minute, 463, 21, Nullsec)
	p := pilot(1, "Hunter", barge, pod(10*time.Hour, 21, Nullsec))
	got := Evaluate([]PilotInput{p}, ctxIn(Nullsec), DefaultSettings()).Pilots[0]
	if got.HuntingKills != 1 || got.PodKills != 0 {
		t.Fatalf("barge+pod: hunting %d pods %d, want 1/0", got.HuntingKills, got.PodKills)
	}
	// A PvP frigate (group 25) then its pod: the frigate is not a hunting kill
	// and the pod finishes the same kill, so neither counts.
	frig := shipOf(5*time.Hour+time.Minute, 25, 22, Nullsec)
	p = pilot(1, "Brawler", frig, pod(5*time.Hour, 22, Nullsec))
	got = Evaluate([]PilotInput{p}, ctxIn(Nullsec), DefaultSettings()).Pilots[0]
	if got.HuntingKills != 0 || got.PodKills != 0 {
		t.Fatalf("frigate+pod: hunting %d pods %d, want 0/0", got.HuntingKills, got.PodKills)
	}
	// The same victim's ship over 5 minutes earlier: the pod stands alone.
	frig = shipOf(5*time.Hour+6*time.Minute, 25, 22, Nullsec)
	p = pilot(1, "Brawler", frig, pod(5*time.Hour, 22, Nullsec))
	if got = Evaluate([]PilotInput{p}, ctxIn(Nullsec), DefaultSettings()).Pilots[0]; got.PodKills != 1 {
		t.Fatalf("pod 6 minutes after the ship: pods %d, want 1", got.PodKills)
	}
}

func TestPodKillsInHighsecOrFleetsDoNotCount(t *testing.T) {
	// Highsec: podding is a gank (already counted) or shooting a criminal.
	p := pilot(1, "AntiGanker", pod(time.Hour, 31, Highsec), pod(2*time.Hour, 32, Highsec), pod(3*time.Hour, 33, Highsec))
	if got := Evaluate([]PilotInput{p}, ctxIn(Highsec), DefaultSettings()).Pilots[0]; got.PodKills != 0 || got.HuntingKills != 0 {
		t.Fatalf("highsec pods: hunting %d pods %d, want 0/0", got.HuntingKills, got.PodKills)
	}
	// Fleet pods (50+) barely count, like every fleet kill.
	f := pod(time.Hour, 41, Nullsec)
	f.Labels, f.AttackerCount = []string{"#:100+"}, 120
	if got := Evaluate([]PilotInput{pilot(1, "Blob", f)}, ctxIn(Nullsec), DefaultSettings()).Pilots[0]; got.PodKills != 0 {
		t.Fatalf("fleet pod: pods %d, want 0", got.PodKills)
	}
}

func TestIsNPCCorp(t *testing.T) {
	for id, want := range map[int64]bool{
		1000115: true, // University of Caille
		1000000: true, 1999999: true,
		999999: false, 2000000: false, 98000001: false, 0: false,
	} {
		if got := IsNPCCorp(id); got != want {
			t.Errorf("IsNPCCorp(%d) = %v, want %v", id, got, want)
		}
	}
}

func TestNPCCorpIsNoGroup(t *testing.T) {
	a := pilot(1, "A", kill(20*day, 26, -1))
	b := pilot(2, "B", kill(20*day, 26, -1))
	a.CorporationID, b.CorporationID = 1000115, 1000115
	ctx := ctxIn(Nullsec)
	ctx.EntityRecent = map[int64]EntityActivity{1000115: {Kills: 900, Ganks: 50}}
	r := Evaluate([]PilotInput{a, b}, ctx, DefaultSettings())
	if len(r.Groups) != 0 {
		t.Fatalf("NPC corp made groups %+v", r.Groups)
	}
	alone := Evaluate([]PilotInput{a}, ctxIn(Nullsec), DefaultSettings())
	if r.Pilots[0].Score != alone.Pilots[0].Score {
		t.Fatalf("NPC corp activity raised the score: %d -> %d", alone.Pilots[0].Score, r.Pilots[0].Score)
	}
}

// inSpace returns n solo kills in space sp.
func inSpace(sp Space, n int) []KillFact {
	var out []KillFact
	for i := 0; i < n; i++ {
		k := kill(time.Duration(i+1)*day, 26, -1)
		k.Space = sp
		out = append(out, k)
	}
	return out
}

func TestSpaceKillsAndAreas(t *testing.T) {
	var kills []KillFact
	kills = append(kills, inSpace(Lowsec, 6)...)
	kills = append(kills, inSpace(Nullsec, 3)...)
	kills = append(kills, inSpace(Highsec, 2)...)  // under the minimum
	kills = append(kills, inSpace(Wormhole, 1)...) // under the minimum
	kills = append(kills, inSpace(UnknownSpace, 4)...)
	r := Evaluate([]PilotInput{pilot(1, "A", kills...)}, ctxIn(Nullsec), DefaultSettings())
	p := r.Pilots[0]
	want := map[Space]int{Lowsec: 6, Nullsec: 3, Highsec: 2, Wormhole: 1}
	if len(p.SpaceKills) != len(want) {
		t.Fatalf("SpaceKills = %v, want %v", p.SpaceKills, want)
	}
	for sp, n := range want {
		if p.SpaceKills[sp] != n {
			t.Fatalf("SpaceKills = %v, want %v", p.SpaceKills, want)
		}
	}
	if len(p.Areas) != 2 || p.Areas[0] != Lowsec || p.Areas[1] != Nullsec {
		t.Fatalf("Areas = %v, want [lowsec nullsec]", p.Areas)
	}
}

func TestAreasNeedAShare(t *testing.T) {
	// 3 highsec kills are a small share of 30: not where they live.
	kills := append(inSpace(Nullsec, 27), inSpace(Highsec, 3)...)
	r := Evaluate([]PilotInput{pilot(1, "A", kills...)}, ctxIn(Nullsec), DefaultSettings())
	if a := r.Pilots[0].Areas; len(a) != 1 || a[0] != Nullsec {
		t.Fatalf("Areas = %v, want [nullsec]", a)
	}
}

func TestAreasSkipFleetKills(t *testing.T) {
	// A blob's nullsec fleet fights say little about where they hunt.
	kills := inSpace(Lowsec, 3)
	for i := 0; i < 10; i++ {
		k := kill(time.Duration(i+1)*day, 26, -1, "#:100+")
		k.AttackerCount = 150
		kills = append(kills, k)
	}
	r := Evaluate([]PilotInput{pilot(1, "A", kills...)}, ctxIn(Nullsec), DefaultSettings())
	p := r.Pilots[0]
	if _, ok := p.SpaceKills[Nullsec]; ok || p.SpaceKills[Lowsec] != 3 {
		t.Fatalf("SpaceKills = %v, want 3 lowsec and fleet kills left out", p.SpaceKills)
	}
	if len(p.Areas) != 1 || p.Areas[0] != Lowsec {
		t.Fatalf("Areas = %v, want [lowsec]", p.Areas)
	}
}

func TestAreasUseTheLast30Days(t *testing.T) {
	// 20 nullsec kills 40-59 days ago, 4 lowsec kills this week: they have
	// moved to lowsec.
	var kills []KillFact
	for i := 0; i < 20; i++ {
		k := kill(time.Duration(40+i)*day, 26, -1)
		kills = append(kills, k)
	}
	kills = append(kills, inSpace(Lowsec, 4)...)
	r := Evaluate([]PilotInput{pilot(1, "A", kills...)}, ctxIn(Nullsec), DefaultSettings())
	p := r.Pilots[0]
	if len(p.Areas) != 1 || p.Areas[0] != Lowsec {
		t.Fatalf("Areas = %v, want [lowsec]", p.Areas)
	}
	if len(p.SpaceKills) != 1 || p.SpaceKills[Lowsec] != 4 {
		t.Fatalf("SpaceKills = %v, want only the 4 recent lowsec kills", p.SpaceKills)
	}
	if p.Kills != 24 {
		t.Fatalf("Kills = %d, want all 24 in the window", p.Kills)
	}
}

func TestHomeSpaceKillsScoreHigher(t *testing.T) {
	// Same kills, one capsuleer in lowsec, one in nullsec; scanned in lowsec.
	low := pilot(1, "Low", inSpace(Lowsec, 4)...)
	null := pilot(2, "Null", inSpace(Nullsec, 4)...)
	r := Evaluate([]PilotInput{low, null}, ctxIn(Lowsec), DefaultSettings())
	if r.Pilots[0].Level != r.Pilots[1].Level {
		t.Fatalf("levels differ: %s vs %s", r.Pilots[0].Level, r.Pilots[1].Level)
	}
	if r.Pilots[0].Score <= r.Pilots[1].Score {
		t.Fatalf("lowsec kills in lowsec scored %d, not above nullsec kills %d", r.Pilots[0].Score, r.Pilots[1].Score)
	}
	// Unknown space boosts nobody.
	u := Evaluate([]PilotInput{low, null}, ctxIn(UnknownSpace), DefaultSettings())
	if u.Pilots[0].Score != u.Pilots[1].Score {
		t.Fatalf("unknown space: %d vs %d", u.Pilots[0].Score, u.Pilots[1].Score)
	}
}

func TestHomeSpaceReason(t *testing.T) {
	kills := append(inSpace(Lowsec, 6), inSpace(Nullsec, 3)...)
	r := Evaluate([]PilotInput{soloBargeHunter(), pilot(2, "A", kills...)}, ctxIn(Lowsec), DefaultSettings())
	const want = "6 of 9 kills in the last 30 days were in lowsec, like this system"
	if got := r.Pilots[1].Reasons; len(got) < 2 || got[1] != want {
		t.Fatalf("Reasons = %q, want %q second", got, want)
	}
	// Scanned in highsec: not one of their areas, no such reason.
	h := Evaluate([]PilotInput{pilot(2, "A", kills...)}, ctxIn(Highsec), DefaultSettings())
	for _, x := range h.Pilots[0].Reasons {
		if strings.Contains(x, "like this system") {
			t.Fatalf("highsec scan got %q", x)
		}
	}
	// A J-space regular says J-space, and a short window names the window.
	s := DefaultSettings()
	s.Window = 7 * day
	w := Evaluate([]PilotInput{pilot(3, "W", inSpace(Wormhole, 3)...)}, ctxIn(Wormhole), s)
	if got := w.Pilots[0].Reasons; len(got) < 2 || got[1] != "3 of 3 kills in your 7-day window were in J-space, like this system" {
		t.Fatalf("Reasons = %q", got)
	}
}
