package scan

import (
	"context"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

var lowLabels = LabelQuality{GankedMatch: 0.82, PaddingMatch: 0.7, GankedSample: 500, PaddingSample: 900}

func ak(id int64, char int64, sys int32, src killmail.LabelSource) store.AttackerKill {
	return store.AttackerKill{CharacterID: char, Killmail: killmail.Killmail{ID: id, SystemID: sys, LabelSource: src}}
}

func spaceOf(sys int32) threat.Space {
	if sys == sysJita {
		return threat.Highsec
	}
	return threat.Nullsec
}

func TestLabelWarningNeedsMeasurement(t *testing.T) {
	aks := []store.AttackerKill{ak(1, 1, sysJita, killmail.SourceArchive)}
	if w := labelWarning(LabelQuality{}, aks, spaceOf, false); w != "" {
		t.Fatalf("no measurement warned: %q", w)
	}
	small := LabelQuality{GankedMatch: 0.5, GankedSample: LabelWarnMinSample - 1}
	if w := labelWarning(small, aks, spaceOf, true); w != "" {
		t.Fatalf("small sample warned: %q", w)
	}
	good := LabelQuality{GankedMatch: 0.95, GankedSample: 500, PaddingMatch: 0.95, PaddingSample: 500}
	if w := labelWarning(good, aks, spaceOf, false); w != "" {
		t.Fatalf("good labels warned: %q", w)
	}
}

func TestLabelWarningGank(t *testing.T) {
	one := labelWarning(lowLabels, []store.AttackerKill{ak(1, 1, sysJita, killmail.SourceArchive), ak(2, 1, sysFar, killmail.SourceArchive)}, spaceOf, true)
	if want := "Gank labels on 1 older kill are estimated (82% accurate); ganks may be miscounted until zKill labels arrive."; one != want {
		t.Fatalf("got  %q\nwant %q", one, want)
	}
	two := labelWarning(lowLabels, []store.AttackerKill{ak(1, 1, sysJita, killmail.SourceArchive), ak(3, 1, sysJita, killmail.SourceArchive)}, spaceOf, true)
	if want := "Gank labels on 2 older kills are estimated (82% accurate); ganks may be miscounted until zKill labels arrive."; two != want {
		t.Fatalf("got  %q\nwant %q", two, want)
	}
}

func TestLabelWarningCountsDistinctKills(t *testing.T) {
	aks := []store.AttackerKill{ak(1, 1, sysJita, killmail.SourceArchive), ak(1, 2, sysJita, killmail.SourceArchive)}
	if w := labelWarning(lowLabels, aks, spaceOf, true); w == "" || w[:len("Gank labels on 1 older kill ")] != "Gank labels on 1 older kill " {
		t.Fatalf("got %q, want the shared kill counted once", w)
	}
}

func TestLabelWarningIgnoresLiveAndEnriched(t *testing.T) {
	aks := []store.AttackerKill{ak(1, 1, sysJita, killmail.SourceLive), ak(2, 1, sysJita, killmail.SourceEnriched)}
	if w := labelWarning(lowLabels, aks, spaceOf, false); w != "" {
		t.Fatalf("warned on zKill-labelled kills: %q", w)
	}
}

func TestLabelWarningPaddingOnlyWhenExcluded(t *testing.T) {
	q := LabelQuality{GankedMatch: 0.99, GankedSample: 500, PaddingMatch: 0.7, PaddingSample: 500}
	aks := []store.AttackerKill{ak(1, 1, sysFar, killmail.SourceArchive)}
	if w := labelWarning(q, aks, spaceOf, true); w != "" {
		t.Fatalf("warned while padding is counted: %q", w)
	}
	want := "Shuttle and rookie ship labels on 1 older kill are estimated (70% accurate); some may be counted or left out wrongly until zKill labels arrive."
	if w := labelWarning(q, aks, spaceOf, false); w != want {
		t.Fatalf("got  %q\nwant %q", w, want)
	}
}

func TestCardCarriesLabelWarning(t *testing.T) {
	st, snap := newEnv(t)
	ctx := context.Background()
	k := kill(1, testNow.Add(-2*time.Hour), sysJita, 1001)
	k.LabelSource = killmail.SourceArchive
	if _, err := st.UpsertKillmails(ctx, []killmail.Killmail{k}); err != nil {
		t.Fatal(err)
	}
	svc := NewService(resolver(), st, snap, func() time.Time { return testNow })
	before, err := svc.Card(ctx, []string{"Bob Hunter"}, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if before.Result.Verdict.LabelWarning != "" {
		t.Fatalf("warned before any measurement: %q", before.Result.Verdict.LabelWarning)
	}
	svc.SetLabelQuality(lowLabels)
	card, err := svc.Card(ctx, []string{"Bob Hunter"}, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if card.Result.Verdict.LabelWarning == "" {
		t.Fatal("no label warning")
	}
	if card.Result.Verdict.Level != before.Result.Verdict.Level {
		t.Fatalf("level changed %s -> %s", before.Result.Verdict.Level, card.Result.Verdict.Level)
	}
}

// SetLabelQuality reports when cards start or stop warning, so the caller
// can re-score cards already on screen; a new rate on the same side of the
// threshold is not a change.
func TestSetLabelQualityReportsWarnChange(t *testing.T) {
	s := &Service{}
	if !s.SetLabelQuality(lowLabels) {
		t.Fatal("first low measurement: want changed")
	}
	again := lowLabels
	again.GankedMatch = 0.8
	if s.SetLabelQuality(again) {
		t.Fatal("still low: want unchanged")
	}
	good := LabelQuality{GankedMatch: 0.95, PaddingMatch: 0.95, GankedSample: 500, PaddingSample: 900}
	if !s.SetLabelQuality(good) {
		t.Fatal("back above the threshold: want changed")
	}
	if s.LabelQuality() != good {
		t.Fatalf("LabelQuality = %+v, want %+v", s.LabelQuality(), good)
	}
	if (&Service{}).SetLabelQuality(good) {
		t.Fatal("first measurement above the threshold: nothing to re-score")
	}
}
