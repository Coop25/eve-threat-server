package store

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
)

func TestLossesSince(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	loss := func(id int64, age time.Duration, victim int64) killmail.Killmail {
		k := testKM(id, now.Add(-age), killmail.SourceLive, nil, killmail.Attacker{CharacterID: 5})
		k.Victim.CharacterID = victim
		return k
	}
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		loss(1, time.Hour, 42), loss(2, 3*time.Hour, 42), loss(3, 50*time.Hour, 42), loss(4, time.Hour, 43),
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.LossesSince(ctx, 42, now.Add(-48*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].KillmailID != 1 || got[1].KillmailID != 2 {
		t.Fatalf("losses = %+v, want kills 1, 2", got)
	}
	if g := got[0]; g.ShipTypeID != 587 || g.SystemID != 30000142 || g.AttackerCount != 2 || g.TotalValue != 12.5 || !g.Time.Equal(now.Add(-time.Hour)) {
		t.Fatalf("loss = %+v", g)
	}
	if got, _ := s.LossesSince(ctx, 42, now.Add(-48*time.Hour), 1); len(got) != 1 {
		t.Fatalf("limit 1 gave %d", len(got))
	}
}

func TestLossesSinceIgnoresZero(t *testing.T) {
	s := NewTestStore(t)
	got, err := s.LossesSince(context.Background(), 0, time.Time{}, 10)
	if got != nil || err != nil {
		t.Fatalf("id 0 = %v, %v", got, err)
	}
}

// A boot cancelled while the victim index builds must leave no index
// behind: the migration has to be transactional, so the rollback removes it
// (a concurrent build would leave an INVALID index that IF NOT EXISTS then
// skips forever).
func TestVictimIndexMigrationRollsBackCleanly(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	body, err := os.ReadFile("../dbschema/sql/013_victim_index.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool().Exec(ctx, `DROP INDEX IF EXISTS killmails_victim_char_idx`); err != nil {
		t.Fatal(err)
	}
	tx, err := s.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(body)); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("migration cannot run in a transaction: %v", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.Pool().QueryRow(ctx, `SELECT count(*) FROM pg_indexes WHERE schemaname = current_schema() AND indexname = 'killmails_victim_char_idx'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d victim indexes left after rollback", n)
	}
}

// Rows with no victim character (structures, deployables) are never looked
// up, so the index leaves them out, and the losses query still uses it with
// a generic plan (a prepared statement that no longer knows the id).
func TestVictimIndexIsPartialAndUsed(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	var def string
	if err := s.Pool().QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE schemaname = current_schema() AND indexname = 'killmails_victim_char_idx'`).Scan(&def); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(def, "WHERE (victim_character_id <> 0)") {
		t.Fatalf("index = %s, want it partial on victim_character_id <> 0", def)
	}
	tx, err := s.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	// Prepare the exact query and force the plan that ignores $1's value.
	// (Exec with no arguments sends the text as is, $n placeholders included.)
	for _, q := range []string{`SET LOCAL plan_cache_mode = force_generic_plan`, "PREPARE losses_q AS " + lossesSQL} {
		if _, err := tx.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := tx.Query(ctx, `EXPLAIN EXECUTE losses_q(42, now(), 10)`)
	if err != nil {
		t.Fatal(err)
	}
	var plan []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(plan, "\n"), "killmails_victim_char_idx") {
		t.Fatalf("losses query does not use the victim index:\n%s", strings.Join(plan, "\n"))
	}
}
