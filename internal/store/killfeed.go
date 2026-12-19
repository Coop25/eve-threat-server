package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/jackc/pgx/v5"
)

// feedKillFilter selects the kills the kill feed shows: the map's (no NPC
// kills, no padding) in known space, which is what the live map stream
// publishes.
const feedKillFilter = mapKillFilter + ` AND solar_system_id < 31000000`

// feedSystemsFilter narrows the feed to the systems in the query parameter
// it names (an int array); NULL, a nil slice, means every system.
func feedSystemsFilter(param string) string {
	return ` AND (` + param + `::int[] IS NULL OR solar_system_id = ANY(` + param + `))`
}

// HourStat is one hour's kill count and ISK destroyed.
type HourStat struct {
	Kills int
	ISK   float64
}

// GroupCount is how many ships of one group were lost. Name is "" for types
// without a known group name.
type GroupCount struct {
	Name  string
	Kills int
}

// KillDayStats is a day's totals for the kill feed.
type KillDayStats struct {
	Kills, Ganks int
	ISK          float64
	// Hours is indexed by UTC hour of day.
	Hours  [24]HourStat
	Groups []GroupCount
}

// KillDayStats totals the feed's kills in the 24 hours from dayStart (a UTC
// midnight): kills, ganks and ISK, per UTC hour, and the topGroups ship groups
// lost most (by count, then name). systems narrows it to those systems; nil
// means all.
func (s *Store) KillDayStats(ctx context.Context, dayStart time.Time, topGroups int, systems []int32) (KillDayStats, error) {
	var out KillDayStats
	dayEnd := dayStart.Add(24 * time.Hour)
	rows, err := s.pool.Query(ctx, `
		SELECT extract(hour FROM killmail_time AT TIME ZONE 'UTC')::int, count(*),
		       count(*) FILTER (WHERE 'ganked' = ANY(labels)), coalesce(sum(total_value), 0)
		  FROM killmails
		 WHERE killmail_time >= $1 AND killmail_time < $2 AND `+feedKillFilter+feedSystemsFilter("$3")+`
		 GROUP BY 1`, dayStart, dayEnd, systems)
	if err != nil {
		return out, fmt.Errorf("kill day hours: %w", err)
	}
	for rows.Next() {
		var hour, kills, ganks int
		var isk float64
		if err := rows.Scan(&hour, &kills, &ganks, &isk); err != nil {
			rows.Close()
			return out, fmt.Errorf("scan kill day hour: %w", err)
		}
		if hour < 0 || hour > 23 {
			continue
		}
		out.Hours[hour] = HourStat{Kills: kills, ISK: isk}
		out.Kills += kills
		out.Ganks += ganks
		out.ISK += isk
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("kill day hours: %w", err)
	}

	rows, err = s.pool.Query(ctx, `
		SELECT coalesce(t.group_name, '') AS g, count(*) AS n
		  FROM killmails k LEFT JOIN ship_types t ON t.type_id = k.victim_ship_type_id
		 WHERE k.killmail_time >= $1 AND k.killmail_time < $2 AND `+feedKillFilter+feedSystemsFilter("$4")+`
		 GROUP BY g ORDER BY n DESC, g LIMIT $3`, dayStart, dayEnd, topGroups, systems)
	if err != nil {
		return out, fmt.Errorf("kill day groups: %w", err)
	}
	defer rows.Close()
	out.Groups = []GroupCount{}
	for rows.Next() {
		var g GroupCount
		if err := rows.Scan(&g.Name, &g.Kills); err != nil {
			return out, fmt.Errorf("scan kill day group: %w", err)
		}
		out.Groups = append(out.Groups, g)
	}
	return out, rows.Err()
}

const feedKillColumns = `killmail_id, killmail_time, solar_system_id,
		       victim_character_id, victim_corporation_id, victim_alliance_id, victim_ship_type_id,
		       attacker_count, labels, npc, solo, awox, total_value`

func scanFeedKill(row pgx.Row) (killmail.Killmail, error) {
	var km killmail.Killmail
	err := row.Scan(&km.ID, &km.Time, &km.SystemID,
		&km.Victim.CharacterID, &km.Victim.CorporationID, &km.Victim.AllianceID, &km.Victim.ShipTypeID,
		&km.AttackerCount, &km.Labels, &km.NPC, &km.Solo, &km.Awox, &km.TotalValue)
	if km.Labels == nil {
		km.Labels = []string{}
	}
	return km, err
}

// FeedKills returns the newest feed kills since the given time, at most
// limit, with their player attackers, in systems (nil means all).
func (s *Store) FeedKills(ctx context.Context, since time.Time, limit int, systems []int32) ([]killmail.Killmail, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+feedKillColumns+` FROM killmails
		 WHERE killmail_time >= $1 AND `+feedKillFilter+feedSystemsFilter("$3")+`
		 ORDER BY killmail_time DESC, killmail_id DESC LIMIT $2`, since, limit, systems)
	if err != nil {
		return nil, fmt.Errorf("feed kills: %w", err)
	}
	defer rows.Close()
	var out []killmail.Killmail
	for rows.Next() {
		km, err := scanFeedKill(rows)
		if err != nil {
			return nil, fmt.Errorf("scan feed kill: %w", err)
		}
		out = append(out, km)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("feed kills: %w", err)
	}
	rows.Close()
	if err := s.feedAttackers(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// feedAttackers fills each kill's player attackers (IDs only; ship type and
// final blow are left out, the feed does not show them).
func (s *Store) feedAttackers(ctx context.Context, kms []killmail.Killmail) error {
	if len(kms) == 0 {
		return nil
	}
	idx := make(map[int64]int, len(kms))
	ids := make([]int64, len(kms))
	for i, km := range kms {
		idx[km.ID] = i
		ids[i] = km.ID
	}
	rows, err := s.pool.Query(ctx, `
		SELECT killmail_id, character_id, corporation_id, alliance_id
		  FROM killmail_attackers WHERE killmail_id = ANY($1)`, ids)
	if err != nil {
		return fmt.Errorf("feed attackers: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var a killmail.Attacker
		if err := rows.Scan(&id, &a.CharacterID, &a.CorporationID, &a.AllianceID); err != nil {
			return fmt.Errorf("scan feed attacker: %w", err)
		}
		if i, ok := idx[id]; ok {
			kms[i].Attackers = append(kms[i].Attackers, a)
		}
	}
	return rows.Err()
}

// BiggestKill returns the most valuable feed kill in the 24 hours from
// dayStart, with its player attackers, or nil when there is none. systems
// narrows it to those systems; nil means all.
func (s *Store) BiggestKill(ctx context.Context, dayStart time.Time, systems []int32) (*killmail.Killmail, error) {
	km, err := scanFeedKill(s.pool.QueryRow(ctx, `SELECT `+feedKillColumns+` FROM killmails
		 WHERE killmail_time >= $1 AND killmail_time < $2 AND `+feedKillFilter+feedSystemsFilter("$3")+`
		 ORDER BY total_value DESC, killmail_id LIMIT 1`, dayStart, dayStart.Add(24*time.Hour), systems))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("biggest kill: %w", err)
	}
	one := []killmail.Killmail{km}
	if err := s.feedAttackers(ctx, one); err != nil {
		return nil, err
	}
	return &one[0], nil
}

// FeedRecentKill identifies a recent feed kill and the parts of it the page
// counts, so a repeat delivery can be applied as a change.
type FeedRecentKill struct {
	ID     int64
	Time   time.Time
	Value  float64
	Ganked bool
	Group  string
}

// FeedRecent lists the feed kills since the given time in systems (nil means
// all), oldest first.
func (s *Store) FeedRecent(ctx context.Context, since time.Time, systems []int32) ([]FeedRecentKill, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT k.killmail_id, k.killmail_time, k.total_value, 'ganked' = ANY(k.labels), coalesce(t.group_name, '')
		  FROM killmails k LEFT JOIN ship_types t ON t.type_id = k.victim_ship_type_id
		 WHERE k.killmail_time >= $1 AND `+feedKillFilter+feedSystemsFilter("$2")+`
		 ORDER BY k.killmail_time, k.killmail_id`, since, systems)
	if err != nil {
		return nil, fmt.Errorf("feed recent: %w", err)
	}
	defer rows.Close()
	var out []FeedRecentKill
	for rows.Next() {
		var k FeedRecentKill
		if err := rows.Scan(&k.ID, &k.Time, &k.Value, &k.Ganked, &k.Group); err != nil {
			return nil, fmt.Errorf("scan feed recent: %w", err)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}
