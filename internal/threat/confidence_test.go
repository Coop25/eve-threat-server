package threat

import (
	"strings"
	"testing"
	"time"
)

func TestConfidence(t *testing.T) {
	want := func(name string, got KillExplanation, level, whyHas string) {
		t.Helper()
		if got.Confidence.Level != level || !strings.Contains(got.Confidence.Why, whyHas) {
			t.Errorf("%s (%s): confidence %+v, want %s containing %q", name, got.Category, got.Confidence, level, whyHas)
		}
	}
	s := DefaultSettings()

	// A gank is proof, whoever matched the CONCORD kill.
	gank := highsec(kill(day, 463, -1, "ganked", "#:5+"))
	want("gank", explainOne(t, gank, s), ConfidenceHigh, "zKillboard matched")
	gank.LabelsOurs = true
	want("our gank", explainOne(t, gank, s), ConfidenceHigh, "we found the CONCORD kill ourselves")

	// Patterns with known exceptions are medium.
	catalyst := highsec(shipOf(day, DestroyerGroupForTest, 5, Highsec))
	catalyst.VictimShipType = 16240
	want("anti-gank", explainOne(t, catalyst, s), ConfidenceMedium, "war or a duel")
	tornado := highsec(kill(day, 513, -1, "#:5+"))
	tornado.AttackerShipType, tornado.AttackerShipGroup = 4310, GankHullGroup
	want("gank hull", explainOne(t, tornado, s), ConfidenceMedium, "no CONCORD response was found")
	want("legal highsec", explainOne(t, highsec(kill(day, 26, -1, "#:2+")), s), ConfidenceMedium, "Inferred")
	t3 := kill(day, 26, -1, "solo")
	t3.AttackerShipGroup = strategicCruiserGroup
	want("strategic cruiser", explainOne(t, t3, s), ConfidenceMedium, "not always")
	recon := kill(day, 26, -1, "solo")
	recon.AttackerShipGroup = 833
	want("force recon", explainOne(t, recon, s), ConfidenceHigh, "built for hunting")

	// Gang size from zKillboard's label, counted, or unknown.
	barge := kill(day, 463, -1, "solo")
	want("barge, labelled solo", explainOne(t, barge, s), ConfidenceHigh, "on the killmail")
	barge.Labels, barge.AttackerCount = nil, 3
	want("barge, 3 attackers counted", explainOne(t, barge, s), ConfidenceMedium, "include NPCs")
	barge.AttackerCount = 0
	want("barge, size unknown", explainOne(t, barge, s), ConfidenceLow, "gang size is unknown")
	// A hunter hull does not rest on the gang size.
	recon.Labels, recon.AttackerCount = nil, 3
	want("recon, counted", explainOne(t, recon, s), ConfidenceHigh, "built for hunting")

	// Unknown space is low, whatever the rule.
	lost := kill(day, 26, -1, "solo")
	lost.Space = UnknownSpace
	want("unknown space", explainOne(t, lost, s), ConfidenceLow, "security is unknown")

	// A kill the settings leave out is certain.
	s.Window = time.Hour
	want("filtered", explainOne(t, kill(day, 26, -1), s), ConfidenceHigh, "Your own settings")
}

// Every kill gets a confidence level and a reason.
func TestEveryKillHasConfidence(t *testing.T) {
	kills := []KillFact{
		kill(day, 26, -1), kill(day, 463, -1, "#:100+"), pod(time.Hour, 3, Nullsec),
		highsec(kill(day, 26, -1, "#:2+")), shipOf(day, 25, 4, Lowsec),
	}
	for i, e := range ExplainKills(kills, ctxIn(Nullsec), DefaultSettings()) {
		if _, ok := confidenceRank[e.Confidence.Level]; !ok || e.Confidence.Why == "" {
			t.Errorf("kill %d (%s): confidence %+v", i, e.Category, e.Confidence)
		}
	}
}
