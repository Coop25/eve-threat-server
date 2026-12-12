package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
)

func testKM(id int64, at time.Time, src killmail.LabelSource, labels []string, atts ...killmail.Attacker) killmail.Killmail {
	return killmail.Killmail{
		ID: id, Hash: "h", Time: at, SystemID: 30000142,
		Victim:        killmail.Victim{CharacterID: 9, CorporationID: 90, AllianceID: 900, ShipTypeID: 587},
		AttackerCount: len(atts) + 1, Labels: labels, TotalValue: 12.5,
		LabelSource: src, Attackers: atts,
	}
}

func countAttackers(t *testing.T, s *Store, id int64) int {
	t.Helper()
	var n int
	if err := s.Pool().QueryRow(context.Background(), `SELECT count(*) FROM killmail_attackers WHERE killmail_id=$1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestUpsertInsertsAndQueries(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	km := testKM(1, now, killmail.SourceLive, []string{"ganked"},
		killmail.Attacker{CharacterID: 11, CorporationID: 110, ShipTypeID: 622, FinalBlow: true},
		killmail.Attacker{CharacterID: 12, CorporationID: 110, ShipTypeID: 623})
	changed, err := s.UpsertKillmails(ctx, []killmail.Killmail{km})
	if err != nil || !slices.Equal(changed, []int64{1}) {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	got, err := s.AttackerKillsSince(ctx, []int64{11}, now.Add(-time.Hour))
	if err != nil || len(got) != 1 {
		t.Fatalf("got=%v err=%v", got, err)
	}
	if got[0].ShipTypeID != 622 || got[0].CharacterID != 11 || !slices.Equal(got[0].Killmail.Labels, []string{"ganked"}) ||
		got[0].Killmail.Victim.ShipTypeID != 587 || got[0].Killmail.LabelSource != killmail.SourceLive {
		t.Fatalf("unexpected %+v", got[0])
	}
}

func TestUpsertArchiveDoesNotDowngradeLive(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceLive, []string{"ganked"},
		killmail.Attacker{CharacterID: 11})}); err != nil {
		t.Fatal(err)
	}
	changed, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceArchive, []string{},
		killmail.Attacker{CharacterID: 12})})
	if err != nil || len(changed) != 0 {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	got, err := s.AttackerKillsSince(ctx, []int64{11}, now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !slices.Equal(got[0].Killmail.Labels, []string{"ganked"}) {
		t.Fatalf("got %+v", got)
	}
	if other, err := s.AttackerKillsSince(ctx, []int64{12}, now.Add(-time.Hour)); err != nil || len(other) != 0 {
		t.Fatal("skipped upsert replaced attackers")
	}
}

func TestUpsertEnrichedUpgradesArchive(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	a := killmail.Attacker{CharacterID: 11}
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceArchive, nil, a)}); err != nil {
		t.Fatal(err)
	}
	changed, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceEnriched, []string{"camp"}, a)})
	if err != nil || !slices.Equal(changed, []int64{1}) {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	got, err := s.AttackerKillsSince(ctx, []int64{11}, now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !slices.Equal(got[0].Killmail.Labels, []string{"camp"}) || got[0].Killmail.LabelSource != killmail.SourceEnriched {
		t.Fatalf("got %+v", got)
	}
}

func TestUpsertReplacesAttackers(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceLive, nil,
		killmail.Attacker{CharacterID: 11}, killmail.Attacker{CharacterID: 12})}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceLive, nil,
		killmail.Attacker{CharacterID: 13})}); err != nil {
		t.Fatal(err)
	}
	if n := countAttackers(t, s, 1); n != 1 {
		t.Fatalf("attackers=%d", n)
	}
	if got, err := s.AttackerKillsSince(ctx, []int64{11, 12}, now.Add(-time.Hour)); err != nil || len(got) != 0 {
		t.Fatalf("old attackers remain: %+v", got)
	}
}

func TestDeleteKillsBefore(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	a := killmail.Attacker{CharacterID: 11}
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		testKM(1, now.Add(-48*time.Hour), killmail.SourceLive, nil, a),
		testKM(2, now, killmail.SourceLive, nil, a)}); err != nil {
		t.Fatal(err)
	}
	n, err := s.DeleteKillsBefore(ctx, now.Add(-24*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if countAttackers(t, s, 1) != 0 || countAttackers(t, s, 2) != 1 {
		t.Fatal("attacker rows not cascaded correctly")
	}
}

func TestEntityKillsSince(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceLive, nil,
		killmail.Attacker{CharacterID: 11, CorporationID: 110, AllianceID: 1100},
		killmail.Attacker{CharacterID: 12, CorporationID: 110, AllianceID: 1100})}); err != nil {
		t.Fatal(err)
	}
	got, err := s.EntityKillsSince(ctx, []int64{110}, nil, now.Add(-time.Hour))
	if err != nil || len(got) != 1 || got[0].CorporationID != 110 || got[0].Killmail.ID != 1 {
		t.Fatalf("corp got=%+v err=%v", got, err)
	}
	got, err = s.EntityKillsSince(ctx, nil, []int64{1100}, now.Add(-time.Hour))
	if err != nil || len(got) != 1 || got[0].AllianceID != 1100 {
		t.Fatalf("alliance got=%+v err=%v", got, err)
	}
}

func TestUpsertDuplicateIDsInBatch(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	a := killmail.Attacker{CharacterID: 11}
	b := killmail.Attacker{CharacterID: 12}
	changed, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		testKM(1, now, killmail.SourceLive, []string{"first"}, a),
		testKM(1, now, killmail.SourceLive, []string{"last"}, b)})
	if err != nil || !slices.Equal(changed, []int64{1}) {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if n := countAttackers(t, s, 1); n != 1 {
		t.Fatalf("attackers=%d", n)
	}
	got, err := s.AttackerKillsSince(ctx, []int64{12}, now.Add(-time.Hour))
	if err != nil || len(got) != 1 || !slices.Equal(got[0].Killmail.Labels, []string{"last"}) {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}

func TestUpsertIdenticalNotChanged(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	km := testKM(1, now, killmail.SourceLive, []string{"x"}, killmail.Attacker{CharacterID: 11})
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{km}); err != nil {
		t.Fatal(err)
	}
	var before time.Time
	if err := s.Pool().QueryRow(ctx, `SELECT updated_at FROM killmails WHERE killmail_id=1`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	changed, err := s.UpsertKillmails(ctx, []killmail.Killmail{km})
	if err != nil || len(changed) != 0 {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	var after time.Time
	if err := s.Pool().QueryRow(ctx, `SELECT updated_at FROM killmails WHERE killmail_id=1`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if !after.Equal(before) {
		t.Fatal("updated_at bumped by identical upsert")
	}
	if countAttackers(t, s, 1) != 1 {
		t.Fatal("attackers lost")
	}
}

func TestUpsertMixedBatch(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	a := killmail.Attacker{CharacterID: 11}
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceLive, []string{"l"}, a)}); err != nil {
		t.Fatal(err)
	}
	changed, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		testKM(1, now, killmail.SourceArchive, nil, a),
		testKM(2, now, killmail.SourceArchive, nil, a),
		testKM(3, now, killmail.SourceLive, nil, a)})
	if err != nil || !slices.Equal(changed, []int64{2, 3}) {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
}

func storedLabels(t *testing.T, s *Store, id int64) ([]string, string) {
	t.Helper()
	var l []string
	var src string
	if err := s.Pool().QueryRow(context.Background(), `SELECT labels, labels_source FROM killmails WHERE killmail_id=$1`, id).Scan(&l, &src); err != nil {
		t.Fatal(err)
	}
	return l, src
}

func TestUpsertSourceRanking(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	a := killmail.Attacker{CharacterID: 11}
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceEnriched, []string{"e"}, a)}); err != nil {
		t.Fatal(err)
	}
	changed, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceArchive, nil, a)})
	if err != nil || len(changed) != 0 {
		t.Fatalf("archive over enriched: changed=%v err=%v", changed, err)
	}
	if l, src := storedLabels(t, s, 1); src != "enriched" || !slices.Equal(l, []string{"e"}) {
		t.Fatalf("downgraded: %v %s", l, src)
	}
	changed, err = s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceLive, []string{"l"}, a)})
	if err != nil || !slices.Equal(changed, []int64{1}) {
		t.Fatalf("live over enriched: changed=%v err=%v", changed, err)
	}
	if l, src := storedLabels(t, s, 1); src != "live" || !slices.Equal(l, []string{"l"}) {
		t.Fatalf("not upgraded: %v %s", l, src)
	}
}

func TestUpsertBatchLimit(t *testing.T) {
	s := NewTestStore(t)
	kms := make([]killmail.Killmail, MaxUpsertBatch+1)
	for i := range kms {
		kms[i] = testKM(int64(i+1), time.Now().UTC(), killmail.SourceLive, nil)
	}
	if _, err := s.UpsertKillmails(context.Background(), kms); err == nil {
		t.Fatal("expected error")
	}
}

func TestUpsertTxRollback(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	tx, err := s.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := UpsertKillmailsTx(ctx, tx, []killmail.Killmail{
		testKM(1, time.Now().UTC(), killmail.SourceLive, nil, killmail.Attacker{CharacterID: 11})})
	if err != nil || len(changed) != 1 {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.Pool().QueryRow(ctx, `SELECT (SELECT count(*) FROM killmails)+(SELECT count(*) FROM killmail_attackers)`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
}

func TestSinceCutoffExcludesOlder(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	att := killmail.Attacker{CharacterID: 11, CorporationID: 110, AllianceID: 1100}
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		testKM(1, now.Add(-48*time.Hour), killmail.SourceLive, nil, att),
		testKM(2, now, killmail.SourceLive, nil, att)}); err != nil {
		t.Fatal(err)
	}
	ak, err := s.AttackerKillsSince(ctx, []int64{11}, now.Add(-time.Hour))
	if err != nil || len(ak) != 1 || ak[0].Killmail.ID != 2 {
		t.Fatalf("ak=%+v err=%v", ak, err)
	}
	ek, err := s.EntityKillsSince(ctx, []int64{110}, []int64{1100}, now.Add(-time.Hour))
	if err != nil || len(ek) != 2 {
		t.Fatalf("ek=%+v err=%v", ek, err)
	}
	for _, e := range ek {
		if e.Killmail.ID != 2 {
			t.Fatalf("old row returned: %+v", e)
		}
	}
}

func TestEntityActivitySince(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	a := func(char, corp, ally int64) killmail.Attacker {
		return killmail.Attacker{CharacterID: char, CorporationID: corp, AllianceID: ally}
	}
	kms := []killmail.Killmail{
		// Two attackers of corp 110 on one killmail count once; ganked.
		testKM(1, now.Add(-time.Hour), killmail.SourceLive, []string{"ganked"}, a(11, 110, 1100), a(12, 110, 1100)),
		testKM(2, now.Add(-2*time.Hour), killmail.SourceLive, nil, a(11, 110, 0)),
		// Too old.
		testKM(3, now.Add(-48*time.Hour), killmail.SourceLive, []string{"ganked"}, a(11, 110, 1100)),
		// Unaffiliated attacker (corp 0, alliance 0) must never match.
		testKM(4, now.Add(-time.Hour), killmail.SourceLive, []string{"ganked"}, a(13, 0, 0)),
	}
	if _, err := s.UpsertKillmails(ctx, kms); err != nil {
		t.Fatal(err)
	}
	got, err := s.EntityActivitySince(ctx, []int64{110, 0}, []int64{1100, 0}, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got[110] != (EntityActivityCounts{Kills: 2, Ganks: 1}) {
		t.Fatalf("corp 110: %+v", got[110])
	}
	if got[1100] != (EntityActivityCounts{Kills: 1, Ganks: 1}) {
		t.Fatalf("alliance 1100: %+v", got[1100])
	}
	if _, ok := got[0]; ok || len(got) != 2 {
		t.Fatalf("id 0 leaked: %+v", got)
	}
	empty, err := s.EntityActivitySince(ctx, []int64{0}, nil, now.Add(-24*time.Hour))
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty: %+v %v", empty, err)
	}
}
