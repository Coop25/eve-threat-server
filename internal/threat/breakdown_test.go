package threat

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// highsec turns a kill into a highsec kill.
func highsec(k KillFact) KillFact {
	k.Space = Highsec
	return k
}

// explainOne classifies a single kill.
func explainOne(t *testing.T, k KillFact, s Settings) KillExplanation {
	t.Helper()
	got := ExplainKills([]KillFact{k}, ctxIn(Nullsec), s)
	if len(got) != 1 {
		t.Fatalf("ExplainKills returned %d explanations, want 1", len(got))
	}
	return got[0]
}

func wantCategory(t *testing.T, name string, got KillExplanation, cat string, counts bool, textHas string) {
	t.Helper()
	if got.Category != cat || got.Counts != counts {
		t.Errorf("%s: category %q counts %v, want %q %v (%q)", name, got.Category, got.Counts, cat, counts, got.Explanation)
	}
	if !strings.Contains(got.Explanation, textHas) {
		t.Errorf("%s: explanation %q, want it to contain %q", name, got.Explanation, textHas)
	}
	wantTrail(t, name, got)
}

// wantTrail checks a kill's steps: the settings check first, then the rules
// in order up to the kill's category, only the last one matched, each with
// its evidence.
func wantTrail(t *testing.T, name string, got KillExplanation) {
	t.Helper()
	checks := []string{CheckSettings}
	if got.Category != CategoryFiltered {
		for _, r := range rules {
			checks = append(checks, r.check)
			if r.category == got.Category {
				break
			}
		}
	}
	if len(got.Steps) != len(checks) {
		t.Fatalf("%s: %d steps %+v, want %d", name, len(got.Steps), got.Steps, len(checks))
	}
	for i, st := range got.Steps {
		last := i == len(got.Steps)-1
		if st.Check != checks[i] || st.Matched != last || st.Detail == "" {
			t.Errorf("%s: step %d = %+v, want check %q matched %v with a detail", name, i, st, checks[i], last)
		}
		if want := map[bool]string{true: "Yes: ", false: "No: "}[st.Matched]; !strings.HasPrefix(st.Detail, want) {
			t.Errorf("%s: step %d detail %q, want it to start %q", name, i, st.Detail, want)
		}
	}
}

func TestBreakdownLegalHighsecTrail(t *testing.T) {
	k := highsec(kill(day, 25, -1, "#:2+"))
	k.AttackerCount = 3
	got := explainOne(t, k, DefaultSettings())
	wantCategory(t, "legal", got, CategoryLegalHighsec, false, "Legal highsec kill")
	for i, want := range map[int]string{
		1:                  `zKillboard's labels for it (#:2+) have no "ganked"`,
		2:                  "not a gank ship",
		3:                  "not a Catalyst, Talos, Tornado or attack battlecruiser",
		4:                  `a small gang (2-9), from zKillboard's "#:2+" label`,
		len(got.Steps) - 1: "inferred from CONCORD staying away",
	} {
		if !strings.Contains(got.Steps[i].Detail, want) {
			t.Errorf("step %d detail %q, want it to contain %q", i, got.Steps[i].Detail, want)
		}
	}
	// Outside highsec the legality check says why it does not apply.
	got = explainOne(t, kill(day, 25, -1, "solo"), DefaultSettings())
	if d := got.Steps[len(got.Steps)-2].Detail; !strings.Contains(d, "no CONCORD and any kill is legal") {
		t.Errorf("nullsec legality detail = %q", d)
	}
}

func TestBreakdownConcordEvidence(t *testing.T) {
	concord := func(k KillFact) string {
		t.Helper()
		got := explainOne(t, k, DefaultSettings())
		if len(got.Steps) < 2 {
			t.Fatalf("steps %+v", got.Steps)
		}
		return got.Steps[1].Detail
	}
	has := func(name, d string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(d, w) {
				t.Errorf("%s: detail %q, want it to contain %q", name, d, w)
			}
		}
	}
	// zKillboard's own label.
	k := highsec(kill(day, 25, -1, "ganked", "#:2+"))
	k.AttackerCount = 3
	has("zkill ganked", concord(k), `Yes: zKillboard labelled it "ganked"`, "lost their ship to CONCORD", "illegal")

	// Labels we worked out from the daily archive.
	k = highsec(kill(day, 25, -1, "#:2+"))
	k.AttackerCount = 3
	k.LabelsOurs = true
	has("archive clean", concord(k), "No: none of its attackers lost a ship to CONCORD in the 10 minutes after", "daily archive")

	k.Labels = append(k.Labels, "ganked")
	has("archive ganked", concord(k), "Yes: one of its attackers lost their ship to CONCORD within 10 minutes after", "daily archive")
}

func TestBreakdownFiltered(t *testing.T) {
	s := DefaultSettings()
	wantCategory(t, "window", explainOne(t, kill(100*day, 463, -1), s), CategoryFiltered, false, "outside your 90-day window")

	only := DefaultSettings()
	only.SpaceFilter = "lowsec"
	wantCategory(t, "space", explainOne(t, kill(day, 463, -1), only), CategoryFiltered, false, "only lowsec kills count")

	off := DefaultSettings()
	off.IncludeStructures, off.IncludeDeployables, off.IncludePadding = false, false, false
	st := kill(day, 1657, -1)
	st.VictimCategory = StructureCategory
	wantCategory(t, "structure", explainOne(t, st, off), CategoryFiltered, false, "structure kills are off")
	dep := kill(day, 1250, -1)
	dep.VictimCategory = DeployableCategory
	wantCategory(t, "deployable", explainOne(t, dep, off), CategoryFiltered, false, "deployable kills are off")
	pad := kill(day, 31, -1, "solo", "padding")
	wantCategory(t, "padding", explainOne(t, pad, off), CategoryFiltered, false, "shuttle and rookie ship kills are off")
	if got := explainOne(t, pad, off); !strings.HasPrefix(got.Explanation, "Not counted by your settings (") {
		t.Errorf("filtered explanation = %q", got.Explanation)
	}
}

func TestBreakdownGank(t *testing.T) {
	// A fleet gank (CONCORD on the mail, 120 attackers) is a gank, not a fleet fight.
	k := highsec(kill(day, 513, -1, "ganked", "#:100+"))
	k.AttackerCount = 120
	wantCategory(t, "fleet gank", explainOne(t, k, DefaultSettings()), CategoryGank, true, "Gank: CONCORD responded")
}

func TestBreakdownGankHull(t *testing.T) {
	k := highsec(kill(day, 25, -1, "#:2+"))
	k.AttackerCount, k.AttackerShipType, k.AttackerShipGroup = 3, 4310, GankHullGroup
	wantCategory(t, "tornado", explainOne(t, k, DefaultSettings()), CategoryGankHull, true, "Highsec kill in a Tornado")
	k.AttackerShipType = 4302 // Oracle: an attack battlecruiser that is not a named gank hull
	wantCategory(t, "abc", explainOne(t, k, DefaultSettings()), CategoryGankHull, true, "Highsec kill in an Attack Battlecruiser")
}

func TestBreakdownFleet(t *testing.T) {
	k := kill(day, 463, -1, "#:100+")
	k.AttackerCount = 150
	wantCategory(t, "fleet", explainOne(t, k, DefaultSettings()), CategoryFleet, false, "Fleet fight (50+ capsuleers): barely counts")
}

func TestBreakdownHuntingPvE(t *testing.T) {
	wantCategory(t, "solo barge", explainOne(t, kill(day, 463, -1), DefaultSettings()), CategoryHuntingPvE, true, "Hunting: killed a Mining Barge solo")
	k := kill(day, 28, -1, "#:5+")
	k.AttackerCount = 6
	wantCategory(t, "gang hauler", explainOne(t, k, DefaultSettings()), CategoryHuntingPvE, true, "Hunting: killed a Hauler in a small gang")
}

func TestBreakdownHuntingHull(t *testing.T) {
	k := kill(day, 26, -1, "#:2+")
	k.AttackerCount, k.AttackerShipGroup = 3, 834
	wantCategory(t, "bomber", explainOne(t, k, DefaultSettings()), CategoryHuntingHull, true, "Hunting: flew a Stealth Bomber")
}

func TestBreakdownPod(t *testing.T) {
	wantCategory(t, "lone pod", explainOne(t, pod(day, 11, Lowsec), DefaultSettings()), CategoryPod, true, "Killed a pod on its own")
}

func TestBreakdownPodFollowUp(t *testing.T) {
	frig := shipOf(5*time.Hour+time.Minute, 25, 22, Nullsec)
	got := ExplainKills([]KillFact{frig, pod(5*time.Hour, 22, Nullsec)}, ctxIn(Nullsec), DefaultSettings())
	wantCategory(t, "frigate", got[0], CategoryPvP, false, "PvP against a combat ship")
	wantCategory(t, "its pod", got[1], CategoryPodFollowUp, false, "Pod of a ship they had just killed")
}

func TestBreakdownAntiGank(t *testing.T) {
	// The victim flew a Tornado in highsec: shooting a criminal.
	tornado := highsec(shipOf(time.Hour+time.Minute, GankHullGroup, 51, Highsec))
	tornado.VictimShipType = 4310
	// The same victim's pod a minute later.
	itsPod := pod(time.Hour, 51, Highsec)
	// A Thrasher (destroyer group 420) with no gank label.
	thrasher := shipOf(2*time.Hour, DestroyerGroupForTest, 52, Highsec)
	thrasher.VictimShipType = ThrasherType
	got := ExplainKills([]KillFact{tornado, itsPod, thrasher}, ctxIn(Highsec), DefaultSettings())
	wantCategory(t, "tornado victim", got[0], CategoryAntiGank, false, "Shot a ganker")
	wantCategory(t, "ganker's pod", got[1], CategoryAntiGank, false, "Shot a ganker")
	wantCategory(t, "thrasher victim", got[2], CategoryAntiGank, false, "legal to shoot")
	// A Corax (another destroyer) and its pod are a plain legal highsec kill.
	corax := shipOf(3*time.Hour+time.Minute, DestroyerGroupForTest, 54, Highsec)
	corax.VictimShipType = 32876
	got = ExplainKills([]KillFact{corax, pod(3*time.Hour, 54, Highsec)}, ctxIn(Highsec), DefaultSettings())
	wantCategory(t, "corax victim", got[0], CategoryLegalHighsec, false, "Legal highsec kill")
	wantCategory(t, "corax pod", got[1], CategoryLegalHighsec, false, "Legal highsec kill")
	// The Thrasher's pod is anti-ganking too.
	thrasherPod := pod(2*time.Hour-time.Minute, 52, Highsec)
	got = ExplainKills([]KillFact{thrasher, thrasherPod}, ctxIn(Highsec), DefaultSettings())
	wantCategory(t, "thrasher", got[0], CategoryAntiGank, false, "Shot a ganker")
	wantCategory(t, "thrasher pod", got[1], CategoryAntiGank, false, "Shot a ganker")
	// A pod with no gank ship before it is a plain legal highsec kill.
	wantCategory(t, "other pod", explainOne(t, pod(time.Hour, 53, Highsec), DefaultSettings()), CategoryLegalHighsec, false, "Legal highsec kill")
}

// An anti-ganker often flies the same ships as the gankers they shoot. A
// Tornado that kills a Catalyst and its pod in highsec is anti-ganking, not
// a gank-ship kill, and does not make its pilot a Ganker.
func TestAntiGankerInGankHull(t *testing.T) {
	inTornado := func(k KillFact) KillFact {
		k.AttackerShipType, k.AttackerShipGroup = 4310, GankHullGroup
		return k
	}
	catalyst := func(age time.Duration, victim int64) KillFact {
		k := inTornado(highsec(shipOf(age, DestroyerGroupForTest, victim, Highsec)))
		k.VictimShipType = 16240
		return k
	}
	kills := []KillFact{
		catalyst(time.Hour+time.Minute, 81),
		inTornado(pod(time.Hour, 81, Highsec)),
		catalyst(2*time.Hour, 82),
	}
	got := ExplainKills(kills, ctxIn(Highsec), DefaultSettings())
	wantCategory(t, "catalyst", got[0], CategoryAntiGank, false, "Shot a ganker")
	wantCategory(t, "catalyst pod", got[1], CategoryAntiGank, false, "Shot a ganker")
	wantCategory(t, "second catalyst", got[2], CategoryAntiGank, false, "Shot a ganker")
	// Anti-gank is asked right after CONCORD, before the gank hull.
	if st := got[0].Steps; len(st) != 3 || st[2].Check != "Shot a ganker in highsec?" {
		t.Errorf("steps = %+v, want settings, CONCORD, then anti-gank", st)
	}
	r := Evaluate([]PilotInput{pilot(1, "AntiGanker", kills...)}, ctxIn(Highsec), DefaultSettings())
	if p := r.Pilots[0]; p.Ganker || p.GankHullKills != 0 || p.Level != LevelLow {
		t.Fatalf("anti-ganker: ganker %v gank hull kills %d level %s", p.Ganker, p.GankHullKills, p.Level)
	}

	// The same Tornado on a miner is still a gank-ship kill.
	barge := inTornado(highsec(shipOf(3*time.Hour, 463, 83, Highsec)))
	wantCategory(t, "tornado on a barge", explainOne(t, barge, DefaultSettings()), CategoryGankHull, true, "Highsec kill in a Tornado")
	// And a kill CONCORD answered is a gank whatever the victim flew.
	ganked := catalyst(4*time.Hour, 84)
	ganked.Labels = append(ganked.Labels, "ganked")
	wantCategory(t, "ganked catalyst", explainOne(t, ganked, DefaultSettings()), CategoryGank, true, "Gank: CONCORD responded")
}

// An anti-ganker in a hunter hull is not hunting either: anti-gank is
// asked before the hunter hull, and scoring leaves the kill out.
func TestAntiGankerInHunterHull(t *testing.T) {
	recon := func(k KillFact) KillFact {
		k.AttackerShipType, k.AttackerShipGroup = 11963, 833 // Force Recon Ship
		return k
	}
	thrasher := recon(highsec(shipOf(time.Hour+time.Minute, DestroyerGroupForTest, 91, Highsec)))
	thrasher.VictimShipType = ThrasherType
	kills := []KillFact{thrasher, recon(pod(time.Hour, 91, Highsec))}
	for i, g := range ExplainKills(kills, ctxIn(Nullsec), DefaultSettings()) {
		wantCategory(t, fmt.Sprintf("recon kill %d", i), g, CategoryAntiGank, false, "Shot a ganker")
	}
	// Scored from nullsec, where hunters drive the level: no hunting kills.
	r := Evaluate([]PilotInput{pilot(1, "AntiGanker", kills...)}, ctxIn(Nullsec), DefaultSettings())
	if p := r.Pilots[0]; p.HuntingKills != 0 || p.Level != LevelLow {
		t.Fatalf("anti-ganker in a recon: %d hunting kills, level %s", p.HuntingKills, p.Level)
	}
	// The same recon on a hauler in lowsec is hunting.
	hauler := recon(shipOf(2*time.Hour, 28, 92, Lowsec))
	wantCategory(t, "recon on a hauler", explainOne(t, hauler, DefaultSettings()), CategoryHuntingPvE, true, "Hunting")
}

func TestBreakdownLegalHighsec(t *testing.T) {
	wantCategory(t, "frigate", explainOne(t, shipOf(day, 25, 61, Highsec), DefaultSettings()), CategoryLegalHighsec, false,
		"Legal highsec kill: the victim was shootable (war target, suspect, criminal, duel or kill right)")
}

func TestBreakdownPvP(t *testing.T) {
	wantCategory(t, "cruiser", explainOne(t, kill(day, 26, -1), DefaultSettings()), CategoryPvP, false, "PvP against a combat ship: not hunting")
}

func TestBreakdownTooBigGangIsNotHunting(t *testing.T) {
	barge := kill(day, 463, -1, "#:10+")
	barge.AttackerCount = 14
	wantCategory(t, "gang barge", explainOne(t, barge, DefaultSettings()), CategoryPvP, false,
		"Killed a Mining Barge in a gang of 10+: too big to count as hunting")
	p := pod(day, 71, Nullsec)
	p.Labels, p.AttackerCount = []string{"#:25+"}, 30
	wantCategory(t, "gang pod", explainOne(t, p, DefaultSettings()), CategoryPvP, false,
		"Killed a pod in a gang of 10+: too big to count as hunting")
	// No size label and no attacker count: the size is unknown.
	unknown := kill(day, 463, -1, "")
	unknown.Labels, unknown.AttackerCount = nil, 0
	wantCategory(t, "unknown size barge", explainOne(t, unknown, DefaultSettings()), CategoryPvP, false,
		"Killed a Mining Barge in a gang of unknown size: too big to count as hunting")
}

func TestBreakdownKeepsInputOrderAndIndex(t *testing.T) {
	kills := []KillFact{kill(100*day, 463, -1), kill(day, 463, -1), kill(day, 26, -1)}
	got := ExplainKills(kills, ctxIn(Nullsec), DefaultSettings())
	want := []string{CategoryFiltered, CategoryHuntingPvE, CategoryPvP}
	for i, e := range got {
		if e.Index != i || e.Category != want[i] {
			t.Fatalf("explanation %d = %+v, want index %d category %s", i, e, i, want[i])
		}
	}
}

func TestBreakdownNearbyNote(t *testing.T) {
	s := DefaultSettings()
	s.NearbyJumps = 3
	got := explainOne(t, kill(3*time.Hour, 26, 2), s)
	if got.Note != "2 jumps away, 3h ago: counts as a nearby kill" {
		t.Fatalf("note = %q", got.Note)
	}
	if got = explainOne(t, kill(30*time.Minute, 26, 0), s); got.Note != "in this system, 30m ago: counts as a nearby kill" {
		t.Fatalf("note = %q", got.Note)
	}
	// Old, far, unknown distance, fleet, or the check off: no note.
	fleet := kill(time.Hour, 26, 1, "#:100+")
	fleet.AttackerCount = 100
	for name, k := range map[string]KillFact{"old": kill(3*day, 26, 1), "far": kill(time.Hour, 26, 5), "unknown": kill(time.Hour, 26, -1), "fleet": fleet} {
		if got := explainOne(t, k, s); got.Note != "" {
			t.Errorf("%s: note = %q, want none", name, got.Note)
		}
	}
	if got := explainOne(t, kill(time.Hour, 26, 1), DefaultSettings()); got.Note != "" {
		t.Errorf("check off: note = %q", got.Note)
	}
}

// counted is what Evaluate counts toward Hunter and Ganker.
func counted(p PilotScore) int { return p.HuntingKills + p.Ganks + p.GankHullKills }

// TestBreakdownCountsMatchEvaluate checks, for a mix of every category, that
// a kill marked as counting is exactly one whose removal lowers what
// Evaluate counts (hunting kills, ganks, gank hull kills).
func TestBreakdownCountsMatchEvaluate(t *testing.T) {
	ganked := highsec(kill(2*day, 513, -1, "ganked", "#:5+"))
	ganked.AttackerCount = 7
	gankHull := highsec(kill(3*day, 25, -1, "#:2+"))
	gankHull.AttackerCount, gankHull.AttackerShipType, gankHull.AttackerShipGroup = 2, 16240, 420
	fleet := kill(4*day, 463, -1, "#:100+")
	fleet.AttackerCount = 150
	bomber := kill(5*day, 26, -1, "#:2+")
	bomber.AttackerCount, bomber.AttackerShipGroup = 2, 834
	tornado := shipOf(6*day+time.Minute, GankHullGroup, 51, Highsec)
	tornado.VictimShipType = 4310
	thrasher := shipOf(7*day, DestroyerGroupForTest, 52, Highsec)
	thrasher.VictimShipType = ThrasherType
	structure := kill(8*day, 1657, -1)
	structure.VictimCategory = StructureCategory

	kills := []KillFact{
		kill(200*day, 463, -1), // filtered: outside the window
		ganked, gankHull, fleet,
		kill(day, 463, -1), // hunting_pve
		bomber,
		pod(9*day, 11, Lowsec),
		shipOf(10*day+time.Minute, 25, 22, Nullsec), pod(10*day, 22, Nullsec), // pvp + its pod
		tornado, pod(6*day, 51, Highsec), thrasher,
		shipOf(11*day, 25, 61, Highsec),
		kill(12*day, 26, -1),
		structure,
	}
	s := DefaultSettings()
	s.IncludeStructures = false
	ctx := ctxIn(Highsec) // the space only picks the scoring profile, not what counts
	exps := ExplainKills(kills, ctx, s)
	cats := map[string]bool{}
	for _, e := range exps {
		cats[e.Category] = true
	}
	for _, c := range Categories {
		if !cats[c] {
			t.Errorf("fixture misses category %s", c)
		}
	}
	all := counted(Evaluate([]PilotInput{pilot(1, "Mix", kills...)}, ctx, s).Pilots[0])
	for i, e := range exps {
		rest := append(append([]KillFact{}, kills[:i]...), kills[i+1:]...)
		without := counted(Evaluate([]PilotInput{pilot(1, "Mix", rest...)}, ctx, s).Pilots[0])
		if lowers := without < all; lowers != e.Counts {
			t.Errorf("kill %d (%s): counts %v, but removing it lowers Evaluate's count: %v (%d -> %d)", i, e.Category, e.Counts, lowers, all, without)
		}
	}
}

func TestEveryCategoryHasALabelAndText(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range Categories {
		if seen[c] {
			t.Fatalf("category %s listed twice", c)
		}
		seen[c] = true
		if CategoryLabel(c) == "" || CategoryText(c) == "" {
			t.Errorf("category %s: label %q text %q", c, CategoryLabel(c), CategoryText(c))
		}
	}
	if len(Categories) != 11 {
		t.Fatalf("%d categories, want 11", len(Categories))
	}
}

// DestroyerGroupForTest is the Destroyer group (Thrasher, Corax, Catalyst).
const DestroyerGroupForTest int32 = 420
