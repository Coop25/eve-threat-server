package ingest

import (
	"context"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/store"
)

func TestRetentionDeletesOld(t *testing.T) {
	st := store.NewTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	cutoff := now.AddDate(0, 0, -37) // 30 days plus the 7 day grace
	mk := func(id int64, at time.Time) killmail.Killmail {
		return killmail.Killmail{ID: id, Time: at, SystemID: 30000001, AttackerCount: 1,
			Victim: killmail.Victim{CharacterID: 9}, LabelSource: killmail.SourceArchive,
			Attackers: []killmail.Attacker{{CharacterID: 11}}}
	}
	if _, err := st.UpsertKillmails(ctx, []killmail.Killmail{
		mk(1, cutoff.Add(-time.Minute)), mk(2, cutoff.Add(time.Minute)), mk(3, now),
	}); err != nil {
		t.Fatal(err)
	}
	n, err := RunRetention(ctx, st, 30, now)
	if err != nil || n != 1 {
		t.Fatalf("deleted %d err %v", n, err)
	}
	rows, err := st.Pool().Query(ctx, `SELECT killmail_id FROM killmails ORDER BY killmail_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if len(ids) != 2 || ids[0] != 2 || ids[1] != 3 {
		t.Fatalf("remaining %v", ids)
	}
	var atts int
	_ = st.Pool().QueryRow(ctx, `SELECT count(*) FROM killmail_attackers WHERE killmail_id = 1`).Scan(&atts)
	if atts != 0 {
		t.Fatalf("attackers of deleted kill remain: %d", atts)
	}
}
