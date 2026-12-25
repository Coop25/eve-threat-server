package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Coop25/eve-threat-server/internal/threat"
	"github.com/jackc/pgx/v5"
)

// ActivityKill is one map-counting kill, summed over its attackers.
type ActivityKill struct {
	ID                                              int64
	Time                                            time.Time
	SystemID                                        int32
	VictimShipType, VictimShipGroup, VictimCategory int32 // group and category 0: type not in static data
	VictimShipName                                  string
	AttackerCount                                   int // the killmail's, NPCs included
	Capsuleers                                      int // player attackers
	Ganked                                          bool
	AttackerGroups                                  []int32 // distinct ship groups capsuleers flew; no pods, structures or unknown types
	FinalCorpID, FinalAllianceID                    int64   // 0 when an NPC had the final blow
}

// ActivitySnapshot is the kills in some systems over a window, with the
// static data and coverage that belong to them.
type ActivitySnapshot struct {
	Kills      []ActivityKill    // newest first, then highest ID
	Security   map[int32]float64 // the requested systems in the static data
	GroupNames map[int32]string  // names of every group in AttackerGroups
	Holes      []Hole            // as CoverageHolesAt
	CaughtUpAt *time.Time        // when the live feed was last at its head; nil before the first time
}

// ErrStaticNotReady is returned while no static data has been loaded yet:
// every system and ship would read as unknown.
var ErrStaticNotReady = errors.New("static data not loaded yet")

// ActivityTimeout is how long one kill activity read may take. Postgres stops
// each of its statements after it too, so a read whose caller has gone cannot
// run on when the cancel request does not get through.
const ActivityTimeout = 4 * time.Second

// activityTx is one unchanging view of the database, so a backfill that
// finishes between the reads cannot make missing kills look complete.
var activityTx = pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}

// SystemActivity reads the map-counting kills in the systems from since to
// now, and the coverage of that window, in one snapshot. Kills up to a minute
// after now are included, for clocks that differ a little.
func (s *Store) SystemActivity(ctx context.Context, systems []int32, since, now time.Time) (ActivitySnapshot, error) {
	var out ActivitySnapshot
	tx, err := s.pool.BeginTx(ctx, activityTx)
	if err != nil {
		return ActivitySnapshot{}, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Compiling the kill query takes longer than it saves, and parallel workers
	// save too little to be worth another CPU of a small server. SET takes no
	// snapshot, so it may come before the lock, whose wait it then bounds.
	if _, err := tx.Exec(ctx, fmt.Sprintf(`SET LOCAL jit = off; SET LOCAL max_parallel_workers_per_gather = 0; SET LOCAL statement_timeout = %d`,
		s.activityTimeout.Milliseconds())); err != nil {
		return ActivitySnapshot{}, fmt.Errorf("activity settings: %w", err)
	}
	// ReplaceStatic truncates these tables, which empties them even for a
	// snapshot taken before it. Locking them before the snapshot (the first
	// query takes it) means they are read whole, old or new.
	if _, err := tx.Exec(ctx, `LOCK TABLE systems, ship_types IN ACCESS SHARE MODE`); err != nil {
		return ActivitySnapshot{}, fmt.Errorf("lock static: %w", err)
	}
	build, err := staticBuild(ctx, tx)
	if err != nil {
		return ActivitySnapshot{}, err
	}
	if build == "" {
		return ActivitySnapshot{}, ErrStaticNotReady
	}
	if out.Security, err = systemSecurity(ctx, tx, systems); err != nil {
		return ActivitySnapshot{}, err
	}
	if out.Kills, err = activityKills(ctx, tx, systems, since, now.Add(time.Minute)); err != nil {
		return ActivitySnapshot{}, err
	}
	if out.GroupNames, err = groupNames(ctx, tx, out.Kills); err != nil {
		return ActivitySnapshot{}, err
	}
	if out.Holes, out.CaughtUpAt, err = coverageHoles(ctx, tx, s.liveOff.Load(), since, now); err != nil {
		return ActivitySnapshot{}, err
	}
	return out, nil
}

// systemSecurity returns the security of each of the systems that is in the
// static data.
func systemSecurity(ctx context.Context, q querier, systems []int32) (map[int32]float64, error) {
	rows, err := q.Query(ctx, `SELECT system_id, security FROM systems WHERE system_id = ANY($1)`, systems)
	if err != nil {
		return nil, fmt.Errorf("activity systems: %w", err)
	}
	defer rows.Close()
	out := map[int32]float64{}
	for rows.Next() {
		var id int32
		var sec float64
		if err := rows.Scan(&id, &sec); err != nil {
			return nil, fmt.Errorf("scan activity system: %w", err)
		}
		out[id] = sec
	}
	return out, rows.Err()
}

// activityKills returns the map-counting kills in the systems in
// [since, until), newest first, then highest ID. An attacker's ship group is
// a subquery, not a join: the planner may answer a join by walking ship_types
// once per kill, which took most of the time.
func activityKills(ctx context.Context, q querier, systems []int32, since, until time.Time) ([]ActivityKill, error) {
	rows, err := q.Query(ctx, `
		SELECT k.killmail_id, k.killmail_time, k.solar_system_id,
		       k.victim_ship_type_id, COALESCE(v.group_id, 0), COALESCE(v.category_id, 0), COALESCE(v.name, ''),
		       k.attacker_count, 'ganked' = ANY(k.labels),
		       a.capsuleers, COALESCE(a.groups, '{}'), COALESCE(a.corp_id, 0), COALESCE(a.alliance_id, 0)
		  FROM killmails k
		  LEFT JOIN ship_types v ON v.type_id = k.victim_ship_type_id
		  LEFT JOIN LATERAL (
		    SELECT count(*) AS capsuleers,
		           array_remove(array_agg(DISTINCT (
		             SELECT t.group_id FROM ship_types t
		              WHERE t.type_id = ka.ship_type_id AND t.category_id = $4 AND t.group_id <> $5)), NULL) AS groups,
		           max(ka.corporation_id) FILTER (WHERE ka.final_blow) AS corp_id,
		           max(ka.alliance_id) FILTER (WHERE ka.final_blow) AS alliance_id
		      FROM killmail_attackers ka
		     WHERE ka.killmail_id = k.killmail_id) a ON true
		 WHERE k.solar_system_id = ANY($1) AND k.killmail_time >= $2 AND k.killmail_time < $3 AND `+mapKillFilter+`
		 ORDER BY k.killmail_time DESC, k.killmail_id DESC`, systems, since, until, threat.ShipCategory, threat.CapsuleGroup)
	if err != nil {
		return nil, fmt.Errorf("activity kills: %w", err)
	}
	defer rows.Close()
	var out []ActivityKill
	for rows.Next() {
		var k ActivityKill
		if err := rows.Scan(&k.ID, &k.Time, &k.SystemID,
			&k.VictimShipType, &k.VictimShipGroup, &k.VictimCategory, &k.VictimShipName,
			&k.AttackerCount, &k.Ganked,
			&k.Capsuleers, &k.AttackerGroups, &k.FinalCorpID, &k.FinalAllianceID); err != nil {
			return nil, fmt.Errorf("scan activity kill: %w", err)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// groupNames returns the name of every ship group the kills' attackers flew.
func groupNames(ctx context.Context, q querier, kills []ActivityKill) (map[int32]string, error) {
	ids := []int32{}
	for _, k := range kills {
		for _, g := range k.AttackerGroups {
			if !slices.Contains(ids, g) {
				ids = append(ids, g)
			}
		}
	}
	rows, err := q.Query(ctx, `SELECT DISTINCT group_id, group_name FROM ship_types WHERE group_id = ANY($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("activity group names: %w", err)
	}
	defer rows.Close()
	out := map[int32]string{}
	for rows.Next() {
		var id int32
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("scan activity group name: %w", err)
		}
		out[id] = name
	}
	return out, rows.Err()
}
