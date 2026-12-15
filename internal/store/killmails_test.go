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

func labelsOf(t *testing.T, s *Store, id int64) (l []string) {
	t.Helper()
	if err := s.Pool().QueryRow(context.Background(), `SELECT labels FROM killmails WHERE killmail_id=$1`, id).Scan(&l); err != nil {
		t.Fatal(err)
	}
	return
}

func TestMarkMidnightGanks(t *testing.T) {
	day := time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)
	hs := []string{"loc:highsec"}
	a := func(c int64) killmail.Attacker { return killmail.Attacker{CharacterID: c} }
	kills := []killmail.Killmail{
		testKM(1, day.Add(-5*time.Minute), killmail.SourceArchive, hs, a(11)),                                // before day: CONCORD at 00:02
		testKM(2, day.Add(24*time.Hour-3*time.Minute), killmail.SourceArchive, hs, a(12)),                    // end of day: CONCORD after midnight
		testKM(3, day.Add(-5*time.Minute), killmail.SourceArchive, hs, a(13)),                                // CONCORD 15 minutes later
		testKM(4, day.Add(-5*time.Minute), killmail.SourceArchive, []string{"loc:lowsec"}, a(11)),            // not highsec
		testKM(5, day.Add(-5*time.Minute), killmail.SourceLive, hs, a(11)),                                   // zKillboard's labels: left alone
		testKM(6, day.Add(12*time.Hour), killmail.SourceArchive, hs, a(14)),                                  // midday: the in-memory check's job
		testKM(7, day.Add(-5*time.Minute), killmail.SourceArchive, []string{"loc:highsec", "ganked"}, a(11)), // already marked
	}
	concord := []killmail.ConcordKill{
		{KillmailID: 101, CharacterID: 11, Time: day.Add(2 * time.Minute)},
		{KillmailID: 102, CharacterID: 12, Time: day.Add(24*time.Hour + 4*time.Minute)},
		{KillmailID: 103, CharacterID: 13, Time: day.Add(10 * time.Minute)},
		{KillmailID: 104, CharacterID: 14, Time: day.Add(12*time.Hour + time.Minute)},
	}
	check := func(t *testing.T, s *Store) {
		t.Helper()
		for id, want := range map[int64]bool{1: true, 2: true, 3: false, 4: false, 5: false, 6: false} {
			if got := slices.Contains(labelsOf(t, s, id), "ganked"); got != want {
				t.Errorf("kill %d ganked = %v, want %v (labels %v)", id, got, want, labelsOf(t, s, id))
			}
		}
		if l := labelsOf(t, s, 7); len(l) != 2 {
			t.Errorf("kill 7 marked twice: %v", l)
		}
	}
	ctx := context.Background()
	// Kills first, then the CONCORD kills of both neighbouring days.
	t.Run("kills first", func(t *testing.T) {
		s := NewTestStore(t)
		if _, err := s.UpsertKillmails(ctx, kills); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveConcordKills(ctx, concord); err != nil {
			t.Fatal(err)
		}
		// Re-saving is a no-op.
		if err := s.SaveConcordKills(ctx, concord); err != nil {
			t.Fatal(err)
		}
		n, err := s.MarkMidnightGanks(ctx, day, 10*time.Minute)
		if err != nil || n != 2 {
			t.Fatalf("marked %d, err %v", n, err)
		}
		check(t, s)
		if n, err := s.MarkMidnightGanks(ctx, day, 10*time.Minute); err != nil || n != 0 {
			t.Fatalf("second run marked %d, err %v", n, err)
		}
	})
	// The other order: the CONCORD kills are stored, the neighbouring day's
	// kills come later and that day's run closes the gap.
	t.Run("concord first", func(t *testing.T) {
		s := NewTestStore(t)
		if err := s.SaveConcordKills(ctx, concord); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpsertKillmails(ctx, kills); err != nil {
			t.Fatal(err)
		}
		// Kill 1 belongs to the day before and kill 2 to this day: each
		// day's own run catches its kill.
		if _, err := s.MarkMidnightGanks(ctx, day.Add(-24*time.Hour), 10*time.Minute); err != nil {
			t.Fatal(err)
		}
		if _, err := s.MarkMidnightGanks(ctx, day.Add(24*time.Hour), 10*time.Minute); err != nil {
			t.Fatal(err)
		}
		check(t, s)
	})
}

func TestDeleteKillsBeforeDropsConcordKills(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if err := s.SaveConcordKills(ctx, []killmail.ConcordKill{
		{KillmailID: 1, CharacterID: 11, Time: now.Add(-48 * time.Hour)},
		{KillmailID: 2, CharacterID: 11, Time: now},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteKillsBefore(ctx, now.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var ids []int64
	if err := s.Pool().QueryRow(ctx, `SELECT array_agg(killmail_id) FROM concord_kills`).Scan(&ids); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids, []int64{2}) {
		t.Fatalf("concord kills left %v, want [2]", ids)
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

func TestEntityGankersSince(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	a := func(char, corp, ally int64) killmail.Attacker {
		return killmail.Attacker{CharacterID: char, CorporationID: corp, AllianceID: ally}
	}
	kms := []killmail.Killmail{
		// Two gankers of corp 110 (alliance 1100); 11 ganks twice, counted once.
		testKM(1, now.Add(-time.Hour), killmail.SourceLive, []string{"ganked"}, a(11, 110, 1100), a(12, 110, 1100)),
		testKM(2, now.Add(-2*time.Hour), killmail.SourceLive, []string{"ganked"}, a(11, 110, 1100)),
		// Not a gank: 14 is no ganker.
		testKM(3, now.Add(-time.Hour), killmail.SourceLive, []string{"solo"}, a(14, 110, 1100)),
		// Too old.
		testKM(4, now.Add(-48*time.Hour), killmail.SourceLive, []string{"ganked"}, a(15, 110, 1100)),
		// Another corp of the same alliance.
		testKM(5, now.Add(-time.Hour), killmail.SourceLive, []string{"ganked"}, a(16, 120, 1100)),
		// Unaffiliated attacker (corp 0, alliance 0) must never match.
		testKM(6, now.Add(-time.Hour), killmail.SourceLive, []string{"ganked"}, a(17, 0, 0)),
	}
	if _, err := s.UpsertKillmails(ctx, kms); err != nil {
		t.Fatal(err)
	}
	got, err := s.EntityGankersSince(ctx, []int64{110, 130, 0}, []int64{1100, 0}, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	sorted := func(ids []int64) []int64 { slices.Sort(ids); return ids }
	if g := sorted(got[110]); !slices.Equal(g, []int64{11, 12}) {
		t.Fatalf("corp 110: %v", g)
	}
	if g := sorted(got[1100]); !slices.Equal(g, []int64{11, 12, 16}) {
		t.Fatalf("alliance 1100: %v", g)
	}
	if len(got) != 2 {
		t.Fatalf("got %v, want only 110 and 1100", got)
	}
	empty, err := s.EntityGankersSince(ctx, []int64{0}, nil, now.Add(-24*time.Hour))
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty: %+v %v", empty, err)
	}
}

func TestArchiveMonthsForCharacters(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	at := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 12, 0, 0, 0, time.UTC) }
	att := killmail.Attacker{CharacterID: 11}
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		testKM(1, at(2026, 3, 31), killmail.SourceArchive, nil, att),
		testKM(2, at(2026, 3, 1), killmail.SourceArchive, nil, att),
		testKM(3, at(2026, 2, 5), killmail.SourceArchive, nil, att),
		testKM(4, at(2026, 1, 5), killmail.SourceLive, nil, att),
		testKM(5, at(2025, 1, 5), killmail.SourceArchive, nil, att), // before the cutoff
		testKM(6, at(2026, 3, 5), killmail.SourceArchive, nil, killmail.Attacker{CharacterID: 12}),
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ArchiveMonthsForCharacters(ctx, []int64{11, 13}, at(2026, 1, 1))
	if err != nil {
		t.Fatal(err)
	}
	want := []YearMonth{{2026, 3}, {2026, 2}}
	if len(got) != 1 || !slices.Equal(got[11], want) {
		t.Fatalf("got %v", got)
	}
}

func TestLabelMatchRate(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if err := s.ReplaceStatic(ctx, "b", nil, nil, nil, []StaticType{
		{ID: 587, Name: "Rifter", GroupID: 25, CategoryID: 6},
		{ID: 670, Name: "Capsule", GroupID: 29, CategoryID: 6},
		{ID: 588, Name: "Reaper", GroupID: 31, CategoryID: 6},
	}); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	mk := func(id int64, at time.Time, ship int32, labels []string, npc bool, victim int64, atts ...int64) killmail.Killmail {
		km := testKM(id, at, killmail.SourceLive, labels)
		km.Victim.ShipTypeID, km.Victim.CharacterID, km.NPC = ship, victim, npc
		for _, a := range atts {
			km.Attackers = append(km.Attackers, killmail.Attacker{CharacterID: a})
		}
		return km
	}
	hs := "loc:highsec"
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		// 1: gank, CONCORD kills attacker 21 five minutes later: ganked both ways.
		mk(1, t0, 587, []string{hs, "ganked"}, false, 100, 21),
		mk(2, t0.Add(5*time.Minute), 587, []string{hs, "npc"}, true, 21, 1000125),
		// 3: live says ganked, but nothing followed: recomputed false (mismatch).
		mk(3, t0.Add(time.Hour), 587, []string{hs, "ganked"}, false, 101, 22),
		// 4: attacker 23 was killed by CONCORD 30 minutes later: not ganked, matches.
		mk(4, t0.Add(2*time.Hour), 587, []string{hs}, false, 102, 23),
		mk(5, t0.Add(2*time.Hour+30*time.Minute), 587, []string{hs, "npc"}, true, 23, 1000125),
		// 6: lowsec kill is excluded from the ganked rate, padding victim matches.
		mk(6, t0.Add(3*time.Hour), 588, []string{"loc:lowsec", "padding"}, false, 103, 24),
		// 7: not a padding victim but live says padding: mismatch.
		mk(7, t0.Add(4*time.Hour), 587, []string{"loc:lowsec", "padding"}, false, 104, 25),
		// 8: archive rows are ignored.
		{ID: 8, Hash: "h", Time: t0, SystemID: 30000142, Victim: killmail.Victim{ShipTypeID: 588}, LabelSource: killmail.SourceArchive},
	}); err != nil {
		t.Fatal(err)
	}
	ganked, padding, nGanked, nPadding, err := s.LabelMatchRate(ctx, t0.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	// 7 live rows. Highsec rows 1..5: ganked matches on 1, 2, 4, 5 and not on 3 => 4/5.
	// Padding: row 6 live+calc, row 7 live only => mismatch; the other 5 rows agree => 6/7.
	if nPadding != 7 || nGanked != 5 || ganked != 0.8 || padding != 6.0/7.0 {
		t.Fatalf("ganked=%v padding=%v nGanked=%d nPadding=%d", ganked, padding, nGanked, nPadding)
	}
}

func TestUpsertRefreshesCachedAffiliations(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	checked := time.Date(2026, 3, 9, 12, 0, 0, 0, time.UTC)
	if err := s.SaveCharacters(ctx, []Character{
		{ID: 9, Name: "Victim", CorporationID: 1, AffiliationCheckedAt: checked},
		{ID: 11, Name: "Hunter", CorporationID: 1, AllianceID: 2, AffiliationCheckedAt: checked},
		{ID: 12, Name: "Fresh", CorporationID: 1, AffiliationCheckedAt: checked.Add(3 * time.Hour)},
	}); err != nil {
		t.Fatal(err)
	}
	older, newer := checked.Add(time.Hour), checked.Add(2*time.Hour)
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		testKM(2, newer, killmail.SourceLive, nil,
			killmail.Attacker{CharacterID: 11, CorporationID: 111, AllianceID: 0},
			killmail.Attacker{CharacterID: 12, CorporationID: 120},
			killmail.Attacker{CharacterID: 13, CorporationID: 130}),
		testKM(1, older, killmail.SourceLive, nil,
			killmail.Attacker{CharacterID: 11, CorporationID: 110, AllianceID: 1100}),
	}); err != nil {
		t.Fatal(err)
	}

	// Hunter takes the newest kill's affiliation and its time.
	c, _, err := s.CharacterByID(ctx, 11)
	if err != nil || c.CorporationID != 111 || c.AllianceID != 0 || !c.AffiliationCheckedAt.Equal(newer) {
		t.Fatalf("hunter %+v err %v", c, err)
	}
	// The victim moves too (testKM's victim is 9 in corp 90, alliance 900).
	if c, _, _ := s.CharacterByID(ctx, 9); c.CorporationID != 90 || c.AllianceID != 900 || !c.AffiliationCheckedAt.Equal(newer) {
		t.Fatalf("victim %+v", c)
	}
	// A check newer than the kill is kept.
	if c, _, _ := s.CharacterByID(ctx, 12); c.CorporationID != 1 {
		t.Fatalf("fresh overwritten: %+v", c)
	}
	// Characters the cache does not know are not added.
	if _, ok, _ := s.CharacterByID(ctx, 13); ok {
		t.Fatal("uncached character was inserted")
	}

	// A later backfill of an older kill does not move anyone back.
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(3, older, killmail.SourceArchive, nil,
		killmail.Attacker{CharacterID: 11, CorporationID: 110})}); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := s.CharacterByID(ctx, 11); c.CorporationID != 111 {
		t.Fatalf("older kill applied: %+v", c)
	}
}
