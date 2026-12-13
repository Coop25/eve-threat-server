package threat

import (
	"reflect"
	"strings"
	"testing"
)

func withLists(l *Lists) Settings {
	s := DefaultSettings()
	s.Lists = l
	return s
}

func charMark(id int64, m Mark) *Lists {
	return &Lists{Characters: map[int64]Mark{id: m}}
}

func TestBlueIsLowAndQuiet(t *testing.T) {
	h := soloBargeHunter()
	r := Evaluate([]PilotInput{h}, ctxIn(Nullsec), withLists(charMark(h.CharacterID, Mark{Standing: StandingBlue, Note: "corp mate", Scope: "server", Kind: "character"})))
	p := r.Pilots[0]
	if p.Level != LevelLow || p.Score != 0 {
		t.Fatalf("blue = level %s score %d, want low 0", p.Level, p.Score)
	}
	if p.Kills != 4 {
		t.Fatalf("Kills = %d, want 4 (blues are still scored)", p.Kills)
	}
	if p.Standing == nil || p.Standing.Standing != StandingBlue {
		t.Fatalf("Standing = %+v, want blue", p.Standing)
	}
	if p.Reasons[0] != "Blue: corp mate" {
		t.Fatalf("Reasons[0] = %q", p.Reasons[0])
	}
	if len(p.Reasons) > maxReasons {
		t.Fatalf("%d reasons", len(p.Reasons))
	}
	if r.Verdict.Level != VerdictQuiet || r.Verdict.Headline != "Looks quiet" {
		t.Fatalf("verdict = %s %q, want quiet", r.Verdict.Level, r.Verdict.Headline)
	}
}

func TestBlueWithoutNote(t *testing.T) {
	h := soloBargeHunter()
	r := Evaluate([]PilotInput{h}, ctxIn(Nullsec), withLists(charMark(h.CharacterID, Mark{Standing: StandingBlue})))
	if got := r.Pilots[0].Reasons[0]; got != "Marked blue" {
		t.Fatalf("Reasons[0] = %q, want Marked blue", got)
	}
}

func TestBlueLeftOutOfGroups(t *testing.T) {
	var ps []PilotInput
	for i := int64(1); i <= 3; i++ {
		p := pilot(i, "M", kill(day, 463, -1))
		p.CorporationID, p.AllianceID = 500, 600
		ps = append(ps, p)
	}
	ctx := ctxIn(Nullsec)
	ctx.EntityRecent = map[int64]EntityActivity{500: {Kills: 9}, 600: {Kills: 9}}
	r := Evaluate(ps, ctx, withLists(&Lists{Corporations: map[int64]Mark{500: {Standing: StandingBlue}}}))
	if len(r.Groups) != 0 {
		t.Fatalf("groups = %+v, want none", r.Groups)
	}
	for _, p := range r.Pilots {
		for _, reason := range p.Reasons {
			if strings.Contains(reason, "possible fleet") {
				t.Fatalf("blue carries a group reason: %q", reason)
			}
		}
	}
}

func TestWatchRaisesToHigh(t *testing.T) {
	p := pilot(7, "Alt")
	r := Evaluate([]PilotInput{p}, ctxIn(Highsec), withLists(charMark(7, Mark{Standing: StandingWatch, Level: LevelHigh, Note: "gank alt"})))
	s := r.Pilots[0]
	if s.Level != LevelHigh || s.Score < 70 || s.Score > 100 {
		t.Fatalf("watched = level %s score %d, want high 70-100", s.Level, s.Score)
	}
	if s.Reasons[0] != "Watchlist: gank alt" {
		t.Fatalf("Reasons[0] = %q", s.Reasons[0])
	}
	if r.Verdict.Level != VerdictDanger || len(r.Verdict.Driving) != 1 || r.Verdict.Driving[0] != 7 {
		t.Fatalf("verdict = %s driving %v, want danger [7]", r.Verdict.Level, r.Verdict.Driving)
	}
}

func TestWatchCautionKeepsHigherLevel(t *testing.T) {
	h := soloBargeHunter()
	r := Evaluate([]PilotInput{h}, ctxIn(Nullsec), withLists(charMark(h.CharacterID, Mark{Standing: StandingWatch, Level: LevelCaution, Note: "scout"})))
	s := r.Pilots[0]
	if s.Level != LevelHigh {
		t.Fatalf("level = %s, want high (watch never lowers)", s.Level)
	}
	if s.Reasons[0] != "Watchlist: scout" || len(s.Reasons) > maxReasons {
		t.Fatalf("reasons = %q", s.Reasons)
	}
}

func TestWatchWithoutNote(t *testing.T) {
	r := Evaluate([]PilotInput{pilot(7, "Alt")}, ctxIn(Nullsec), withLists(charMark(7, Mark{Standing: StandingWatch, Level: LevelCaution})))
	s := r.Pilots[0]
	if s.Reasons[0] != "On the watchlist" || s.Level != LevelCaution {
		t.Fatalf("watched = %s %q", s.Level, s.Reasons)
	}
	if r.Verdict.Level != VerdictCaution {
		t.Fatalf("verdict = %s, want caution", r.Verdict.Level)
	}
}

func TestBlueBeatsWatchAcrossKinds(t *testing.T) {
	p := pilot(7, "Alt", kill(day, 463, -1))
	p.AllianceID = 600
	l := &Lists{
		Characters: map[int64]Mark{7: {Standing: StandingWatch, Level: LevelHigh}},
		Alliances:  map[int64]Mark{600: {Standing: StandingBlue, Kind: "alliance"}},
	}
	s := Evaluate([]PilotInput{p}, ctxIn(Nullsec), withLists(l)).Pilots[0]
	if s.Standing == nil || s.Standing.Standing != StandingBlue || s.Level != LevelLow {
		t.Fatalf("got %+v level %s, want blue low", s.Standing, s.Level)
	}
}

func TestMarkForMostSpecific(t *testing.T) {
	p := pilot(7, "Alt")
	p.CorporationID = 500
	l := &Lists{
		Characters:   map[int64]Mark{7: {Standing: StandingWatch, Level: LevelCaution, Kind: "character", Note: "c"}},
		Corporations: map[int64]Mark{500: {Standing: StandingWatch, Level: LevelHigh, Kind: "corporation"}},
	}
	m, ok := l.MarkFor(p)
	if !ok || m.Kind != "character" || m.Level != LevelHigh || m.Note != "c" {
		t.Fatalf("MarkFor = %+v %v, want character mark at high", m, ok)
	}
	var nilLists *Lists
	if _, ok := nilLists.MarkFor(p); ok {
		t.Fatal("nil lists matched")
	}
	if _, ok := (&Lists{Corporations: map[int64]Mark{0: {Standing: StandingBlue}}}).MarkFor(pilot(8, "x")); ok {
		t.Fatal("corporation id 0 matched")
	}
}

func TestNilListsUnchanged(t *testing.T) {
	in := []PilotInput{soloBargeHunter(), highsecGanker()}
	a := Evaluate(in, ctxIn(Nullsec), DefaultSettings())
	b := Evaluate(in, ctxIn(Nullsec), withLists(&Lists{}))
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("empty lists changed the result:\n%+v\n%+v", a, b)
	}
}

func TestSettingsComparableWithLists(t *testing.T) {
	l := &Lists{}
	a, b := withLists(l), withLists(l)
	if a != b {
		t.Fatal("settings with the same lists differ")
	}
	m := map[Settings]int{a: 1}
	if m[b] != 1 {
		t.Fatal("not usable as a map key")
	}
}

func TestServerWatchBeatsPersonalBlue(t *testing.T) {
	p := pilot(7, "Spy")
	p.AllianceID = 600
	l := &Lists{
		Characters: map[int64]Mark{7: {Standing: StandingWatch, Level: LevelHigh, Scope: "server", Kind: "character", Note: "awoxer"}},
		Alliances:  map[int64]Mark{600: {Standing: StandingBlue, Scope: "personal", Kind: "alliance"}},
	}
	m, ok := l.MarkFor(p)
	if !ok || m.Standing != StandingWatch || m.Scope != "server" {
		t.Fatalf("MarkFor = %+v, want the server watch (a personal blue cannot hide it)", m)
	}
	l.Alliances[600] = Mark{Standing: StandingBlue, Scope: "server", Kind: "alliance"}
	if m, _ := l.MarkFor(p); m.Standing != StandingBlue {
		t.Fatalf("server blue vs server watch = %+v, want blue", m)
	}
	l = &Lists{
		Characters: map[int64]Mark{7: {Standing: StandingWatch, Level: LevelHigh, Scope: "personal", Kind: "character"}},
		Alliances:  map[int64]Mark{600: {Standing: StandingBlue, Scope: "server", Kind: "alliance"}},
	}
	if m, _ := l.MarkFor(p); m.Standing != StandingBlue {
		t.Fatalf("server blue vs personal watch = %+v, want blue", m)
	}
}
