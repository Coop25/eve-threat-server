package store

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var activityTypes = []StaticType{
	{ID: 587, Name: "Rifter", GroupID: 25, CategoryID: 6, GroupName: "Frigate"},
	{ID: 11192, Name: "Buzzard", GroupID: 830, CategoryID: 6, GroupName: "Covert Ops"},
	{ID: 12032, Name: "Manticore", GroupID: 834, CategoryID: 6, GroupName: "Stealth Bomber"},
	{ID: 12034, Name: "Hound", GroupID: 834, CategoryID: 6, GroupName: "Stealth Bomber"},
	{ID: 670, Name: "Capsule", GroupID: 29, CategoryID: 6, GroupName: "Capsule"},
	{ID: 35833, Name: "Fortizar", GroupID: 1657, CategoryID: 65, GroupName: "Citadel"},
}

var activitySystems = []StaticSystem{
	{ID: 31000005, Name: "Thera", Security: -0.99},
	{ID: 30000142, Name: "Jita", Security: 0.9},
	{ID: 30002813, Name: "Tama", Security: 0.3},
}

func TestSystemActivity(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	since := now.AddDate(0, 0, -7)
	if err := s.ReplaceStatic(ctx, "b1", activitySystems, nil, nil, activityTypes); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkCaughtUp(ctx, now.Add(-2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	kill := func(id int64, system int32, at time.Time, victimShip int32, labels []string, atts ...killmail.Attacker) killmail.Killmail {
		km := mapKM(id, system, at, labels, false)
		km.Victim.ShipTypeID, km.Attackers = victimShip, atts
		km.AttackerCount = len(atts) + 3 // NPCs too
		return km
	}
	npc := kill(20, 31000005, now.Add(-time.Hour), 587, nil)
	npc.NPC = true
	at := now.Add(-time.Hour)
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		// One bomber among two capsuleers.
		kill(1, 31000005, at, 11192, []string{"ganked"},
			killmail.Attacker{CharacterID: 11, CorporationID: 110, AllianceID: 1100, ShipTypeID: 12032},
			killmail.Attacker{CharacterID: 12, CorporationID: 120, AllianceID: 1200, ShipTypeID: 587, FinalBlow: true}),
		// The same time: the higher ID is first. Both flew a bomber.
		kill(2, 30000142, at, 670, nil,
			killmail.Attacker{CharacterID: 11, CorporationID: 110, ShipTypeID: 12032, FinalBlow: true},
			killmail.Attacker{CharacterID: 12, CorporationID: 120, ShipTypeID: 12034}),
		// An NPC had the final blow; the capsuleers were in a pod, in an
		// unknown ship and at a structure's guns. The victim's ship is unknown
		// too.
		kill(3, 31000005, now.Add(-2*time.Hour), 99999, nil,
			killmail.Attacker{CharacterID: 11, CorporationID: 110, AllianceID: 1100, ShipTypeID: 670},
			killmail.Attacker{CharacterID: 12, CorporationID: 120, AllianceID: 1200, ShipTypeID: 88888},
			killmail.Attacker{CharacterID: 13, CorporationID: 130, ShipTypeID: 35833}),
		kill(4, 30000142, since, 587, nil),                   // the window's first instant
		kill(5, 30000142, now.Add(30*time.Second), 587, nil), // a clock slightly ahead
		// None of these count.
		npc,
		kill(21, 31000005, at, 587, []string{"padding"}),
		kill(22, 31000005, since.Add(-time.Second), 587, nil),
		kill(23, 31000005, now.Add(time.Hour), 587, nil),
		kill(24, 30002813, at, 587, nil), // not asked for
	}); err != nil {
		t.Fatal(err)
	}

	got, err := s.SystemActivity(ctx, []int32{31000005, 30000142, 39999999}, since, now)
	if err != nil {
		t.Fatal(err)
	}
	for i := range got.Kills {
		got.Kills[i].Time = got.Kills[i].Time.UTC()
		slices.Sort(got.Kills[i].AttackerGroups)
	}
	rifter := func(id int64, at time.Time) ActivityKill {
		return ActivityKill{ID: id, Time: at, SystemID: 30000142, VictimShipType: 587, VictimShipGroup: 25, VictimCategory: 6,
			VictimShipName: "Rifter", AttackerCount: 3, AttackerGroups: []int32{}}
	}
	want := []ActivityKill{
		rifter(5, now.Add(30*time.Second)),
		{ID: 2, Time: at, SystemID: 30000142, VictimShipType: 670, VictimShipGroup: 29, VictimCategory: 6, VictimShipName: "Capsule",
			AttackerCount: 5, Capsuleers: 2, AttackerGroups: []int32{834}, FinalCorpID: 110},
		{ID: 1, Time: at, SystemID: 31000005, VictimShipType: 11192, VictimShipGroup: 830, VictimCategory: 6, VictimShipName: "Buzzard",
			AttackerCount: 5, Capsuleers: 2, Ganked: true, AttackerGroups: []int32{25, 834}, FinalCorpID: 120, FinalAllianceID: 1200},
		{ID: 3, Time: now.Add(-2 * time.Hour), SystemID: 31000005, VictimShipType: 99999,
			AttackerCount: 6, Capsuleers: 3, AttackerGroups: []int32{}},
		rifter(4, since),
	}
	if len(got.Kills) != len(want) {
		t.Fatalf("kills = %+v", got.Kills)
	}
	for i := range want {
		if !reflect.DeepEqual(got.Kills[i], want[i]) {
			t.Errorf("kill %d = %+v\nwant %+v", i, got.Kills[i], want[i])
		}
	}
	if want := map[int32]float64{31000005: -0.99, 30000142: 0.9}; !reflect.DeepEqual(got.Security, want) {
		t.Errorf("security = %v, want %v", got.Security, want)
	}
	if want := map[int32]string{25: "Frigate", 834: "Stealth Bomber"}; !reflect.DeepEqual(got.GroupNames, want) {
		t.Errorf("group names = %v, want %v", got.GroupNames, want)
	}
	if got.CaughtUpAt == nil || !got.CaughtUpAt.Equal(now.Add(-2*time.Minute)) {
		t.Errorf("caught up at %v", got.CaughtUpAt)
	}
	holes, err := s.CoverageHolesAt(ctx, since, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(holes) == 0 || !reflect.DeepEqual(got.Holes, holes) {
		t.Errorf("holes = %v, want %v", got.Holes, holes)
	}
}

func TestSystemActivityNeedsStatic(t *testing.T) {
	s := NewTestStore(t)
	now := time.Now()
	if _, err := s.SystemActivity(context.Background(), []int32{30000142}, now.AddDate(0, 0, -7), now); !errors.Is(err, ErrStaticNotReady) {
		t.Fatalf("err = %v, want ErrStaticNotReady", err)
	}
}

// With live ingest off, a feed that was at its head a moment ago is no proof
// of current kills.
func TestSystemActivityLiveOff(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	if err := s.ReplaceStatic(ctx, "b1", activitySystems, nil, nil, activityTypes); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkCaughtUp(ctx, now); err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{true, false} {
		s.SetLiveIngestEnabled(on)
		got, err := s.SystemActivity(ctx, []int32{30000142}, now.AddDate(0, 0, -7), now)
		if err != nil {
			t.Fatal(err)
		}
		if hole := hasHole(got.Holes, "live"); hole == on {
			t.Errorf("live ingest on = %v: live hole = %v", on, hole)
		}
	}
}

// A failed coverage check gives nothing that could be taken for an answer.
func TestSystemActivityCoverageError(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now()
	if err := s.ReplaceStatic(ctx, "b1", activitySystems, nil, nil, activityTypes); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool().Exec(ctx, `DROP TABLE ingest_state`); err != nil {
		t.Fatal(err)
	}
	got, err := s.SystemActivity(ctx, []int32{30000142}, now.AddDate(0, 0, -7), now)
	if err == nil || !reflect.DeepEqual(got, ActivitySnapshot{}) {
		t.Fatalf("got %+v, err %v; want an empty snapshot and an error", got, err)
	}
}

// A backfill that finishes between the reads must not make an answer without
// its kills look complete: SystemActivity has read the kills when it stops at
// the locked gaps, and only then is the missing kill stored.
func TestSystemActivitySnapshot(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	since := now.AddDate(0, 0, -7)
	if err := s.ReplaceStatic(ctx, "b1", activitySystems, nil, nil, activityTypes); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordGap(ctx, now.Add(-3*time.Hour), now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	systems := []int32{30000142}
	got := activityWhileLocked(t, s, "ingest_gaps", systems, since, now,
		func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `LOCK TABLE ingest_gaps IN ACCESS EXCLUSIVE MODE`)
			return err
		},
		func(ctx context.Context, tx pgx.Tx) error {
			if _, err := UpsertKillmailsTx(ctx, tx, []killmail.Killmail{mapKM(1, 30000142, now.Add(-2*time.Hour), nil, false)}); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE ingest_gaps SET resolved_at = now()`)
			return err
		})
	if len(got.Kills) != 0 || !hasHole(got.Holes, "gap") {
		t.Errorf("kills = %+v, holes = %v; want no kill and the gap", got.Kills, got.Holes)
	}
	// The backfill did land: a new read has the kill and no gap.
	got, err := s.SystemActivity(ctx, systems, since, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Kills) != 1 || hasHole(got.Holes, "gap") {
		t.Errorf("afterwards: kills = %+v, holes = %v; want the kill and no gap", got.Kills, got.Holes)
	}
}

// Static data is replaced with TRUNCATE, which empties the tables even for a
// snapshot taken before it: the read has to wait for the new data instead of
// finding every system and ship unknown.
func TestSystemActivityDuringStaticReload(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	if err := s.ReplaceStatic(ctx, "b1", activitySystems, nil, nil, activityTypes); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{mapKM(1, 30000142, now.Add(-time.Hour), nil, false)}); err != nil {
		t.Fatal(err)
	}
	got := activityWhileLocked(t, s, "systems", []int32{30000142}, now.AddDate(0, 0, -7), now,
		func(ctx context.Context, tx pgx.Tx) error {
			for _, q := range []string{
				`CREATE TEMP TABLE sys ON COMMIT DROP AS SELECT * FROM systems`,
				`CREATE TEMP TABLE typ ON COMMIT DROP AS SELECT * FROM ship_types`,
				`TRUNCATE systems, regions, system_neighbours, ship_types`,
				`INSERT INTO systems SELECT * FROM sys`,
				`INSERT INTO ship_types SELECT * FROM typ`,
			} {
				if _, err := tx.Exec(ctx, q); err != nil {
					return err
				}
			}
			return nil
		}, nil)
	if _, known := got.Security[30000142]; !known || len(got.Kills) != 1 || got.Kills[0].VictimShipGroup != 25 {
		t.Fatalf("read during a static reload: %+v", got)
	}
}

// Postgres itself stops a read that takes too long, even one waiting for a
// lock, and the connection goes back without the limit.
func TestSystemActivityStatementTimeout(t *testing.T) {
	s := NewTestStore(t)
	s.activityTimeout = 100 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	now := time.Now()
	if err := s.ReplaceStatic(ctx, "b1", activitySystems, nil, nil, activityTypes); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"ship_types", "ingest_gaps"} {
		tx, err := s.Pool().Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		if _, err := tx.Exec(ctx, `LOCK TABLE `+table+` IN ACCESS EXCLUSIVE MODE`); err != nil {
			t.Fatal(err)
		}
		got, err := s.SystemActivity(ctx, []int32{30000142}, now.AddDate(0, 0, -7), now)
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); !ok || pgErr.Code != "57014" || !reflect.DeepEqual(got, ActivitySnapshot{}) {
			t.Fatalf("%s locked: got %+v, err %v; want an empty snapshot and SQLSTATE 57014", table, got, err)
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range s.Pool().AcquireAllIdle(ctx) {
		var timeout string
		if err := c.QueryRow(ctx, `SHOW statement_timeout`).Scan(&timeout); err != nil || timeout != "0" {
			t.Errorf("statement_timeout left on a connection: %q, %v", timeout, err)
		}
		c.Release()
	}
}

func hasHole(holes []Hole, kind string) bool {
	return slices.ContainsFunc(holes, func(h Hole) bool { return h.Kind == kind })
}

// activityWhileLocked runs SystemActivity against a transaction that locks
// table: lock runs in it first, then, once SystemActivity waits for that
// table, change (unless nil), and the transaction commits. It returns what
// SystemActivity read. However the test ends, the lock is released and
// SystemActivity has returned.
func activityWhileLocked(t *testing.T, s *Store, table string, systems []int32, since, now time.Time, lock, change func(context.Context, pgx.Tx) error) ActivitySnapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	tx, err := s.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var pid int
	if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if err := lock(ctx, tx); err != nil {
		t.Fatal(err)
	}

	var got ActivitySnapshot
	var gotErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		got, gotErr = s.SystemActivity(ctx, systems, since, now)
	}()
	defer func() { cancel(); <-done }()

	// The table is looked up in this test's own schema, and the blocker is
	// this transaction, so another test's lock is never taken for this one.
	for waiting := false; !waiting; {
		select {
		case <-done:
			t.Fatalf("SystemActivity did not wait for %s: %+v, %v", table, got, gotErr)
		case <-time.After(10 * time.Millisecond):
		}
		if err := s.Pool().QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM pg_locks
			 WHERE NOT granted AND relation = $1::text::regclass AND $2 = ANY(pg_blocking_pids(pid)))`, table, pid).Scan(&waiting); err != nil {
			t.Fatalf("waiting for SystemActivity to reach %s: %v", table, err)
		}
	}
	if change != nil {
		if err := change(ctx, tx); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	<-done
	if gotErr != nil {
		t.Fatal(gotErr)
	}
	return got
}
