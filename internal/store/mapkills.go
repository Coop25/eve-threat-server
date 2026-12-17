package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
)

// SystemHeat is a system's kill and gank counts over a window.
type SystemHeat struct {
	SystemID     int32
	Kills, Ganks int
}

// mapKillFilter excludes NPC kills and padding, which never count on the map.
const mapKillFilter = `NOT npc AND NOT ('padding' = ANY(labels))`

// MapHeat counts kills and ganks per system since the given time.
func (s *Store) MapHeat(ctx context.Context, since time.Time) ([]SystemHeat, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT solar_system_id, count(*), count(*) FILTER (WHERE 'ganked' = ANY(labels))
		  FROM killmails WHERE killmail_time >= $1 AND `+mapKillFilter+`
		 GROUP BY solar_system_id ORDER BY solar_system_id`, since)
	if err != nil {
		return nil, fmt.Errorf("map heat: %w", err)
	}
	defer rows.Close()
	var out []SystemHeat
	for rows.Next() {
		var h SystemHeat
		if err := rows.Scan(&h.SystemID, &h.Kills, &h.Ganks); err != nil {
			return nil, fmt.Errorf("scan map heat: %w", err)
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// RecentKill is a map-counting kill identified for the live map's dedupe.
type RecentKill struct {
	ID       int64
	SystemID int32
	Time     time.Time
	Ganked   bool
}

// MapRecent lists the map-counting kills since the given time, oldest first.
func (s *Store) MapRecent(ctx context.Context, since time.Time) ([]RecentKill, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT killmail_id, solar_system_id, killmail_time, 'ganked' = ANY(labels)
		  FROM killmails WHERE killmail_time >= $1 AND `+mapKillFilter+`
		 ORDER BY killmail_time, killmail_id`, since)
	if err != nil {
		return nil, fmt.Errorf("map recent: %w", err)
	}
	defer rows.Close()
	var out []RecentKill
	for rows.Next() {
		var k RecentKill
		if err := rows.Scan(&k.ID, &k.SystemID, &k.Time, &k.Ganked); err != nil {
			return nil, fmt.Errorf("scan map recent: %w", err)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// SystemKills returns the newest map-counting kills in a system in
// [since, until) that pass f, at most limit. Attackers are not populated.
func (s *Store) SystemKills(ctx context.Context, systemID int32, since, until time.Time, f KillFilter, limit int) ([]killmail.Killmail, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT killmail_id, killmail_time, solar_system_id,
		       victim_character_id, victim_corporation_id, victim_alliance_id, victim_ship_type_id,
		       attacker_count, labels, npc, solo, awox, total_value
		  FROM killmails k
		 WHERE solar_system_id = $1 AND killmail_time >= $2 AND killmail_time < $3 AND `+mapKillFilter+
		killFilterSQL(f, "$2", "$3", "$5", "$6")+`
		 ORDER BY killmail_time DESC, killmail_id DESC LIMIT $4`, filterArgs(f, systemID, since, until, limit)...)
	if err != nil {
		return nil, fmt.Errorf("system kills: %w", err)
	}
	defer rows.Close()
	var out []killmail.Killmail
	for rows.Next() {
		var km killmail.Killmail
		if err := rows.Scan(&km.ID, &km.Time, &km.SystemID,
			&km.Victim.CharacterID, &km.Victim.CorporationID, &km.Victim.AllianceID, &km.Victim.ShipTypeID,
			&km.AttackerCount, &km.Labels, &km.NPC, &km.Solo, &km.Awox, &km.TotalValue); err != nil {
			return nil, fmt.Errorf("scan system kill: %w", err)
		}
		if km.Labels == nil {
			km.Labels = []string{}
		}
		out = append(out, km)
	}
	return out, rows.Err()
}

// HistoryBucket is one system's map-counting kills in one hour or day (UTC).
type HistoryBucket struct {
	Start        time.Time
	SystemID     int32
	Kills, Ganks int
}

// MapHistory counts map-counting kills that pass f per system per UTC hour
// (hourly) or day in [from, until), ordered by bucket then system.
func (s *Store) MapHistory(ctx context.Context, from, until time.Time, hourly bool, f KillFilter) ([]HistoryBucket, error) {
	unit := "day"
	if hourly {
		unit = "hour"
	}
	rows, err := s.pool.Query(ctx, `
		SELECT date_trunc('`+unit+`', killmail_time AT TIME ZONE 'UTC') AS b, solar_system_id,
		       count(*), count(*) FILTER (WHERE 'ganked' = ANY(labels))
		  FROM killmails k WHERE killmail_time >= $1 AND killmail_time < $2 AND `+mapKillFilter+
		killFilterSQL(f, "$1", "$2", "$3", "$4")+`
		 GROUP BY 1, 2 ORDER BY 1, 2`, filterArgs(f, from, until)...)
	if err != nil {
		return nil, fmt.Errorf("map history: %w", err)
	}
	defer rows.Close()
	var out []HistoryBucket
	for rows.Next() {
		var b HistoryBucket
		if err := rows.Scan(&b.Start, &b.SystemID, &b.Kills, &b.Ganks); err != nil {
			return nil, fmt.Errorf("scan map history: %w", err)
		}
		// date_trunc of a UTC wall time gives a zoneless timestamp; it is UTC.
		b.Start = time.Date(b.Start.Year(), b.Start.Month(), b.Start.Day(), b.Start.Hour(), 0, 0, 0, time.UTC)
		out = append(out, b)
	}
	return out, rows.Err()
}
