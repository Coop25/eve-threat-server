package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Coop25/eve-threat-server/internal/threat"
)

// ConcordCount is how many ships a capsuleer lost to CONCORD. NoKill is how
// many of those had no kill by them in the threat.ConcordWindow before: an
// attack whose victim got away, or a ship lost on purpose or by mistake.
type ConcordCount struct {
	Losses, NoKill int
}

// ConcordLossCounts counts the characters' losses to CONCORD since the
// cutoff; characters without any are absent.
func (s *Store) ConcordLossCounts(ctx context.Context, ids []int64, since time.Time) (map[int64]ConcordCount, error) {
	out := map[int64]ConcordCount{}
	ids = nonZero(ids)
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT c.character_id, count(*), count(*) FILTER (WHERE NOT EXISTS (
		           SELECT 1 FROM killmail_attackers a
		            WHERE a.character_id = c.character_id
		              AND a.killmail_time >= c.killmail_time - $3::float8 * interval '1 second'
		              AND a.killmail_time <= c.killmail_time))
		  FROM concord_kills c
		 WHERE c.character_id = ANY($1) AND c.killmail_time >= $2
		 GROUP BY c.character_id`, ids, since, threat.ConcordWindow.Seconds())
	if err != nil {
		return nil, fmt.Errorf("concord loss counts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var c ConcordCount
		if err := rows.Scan(&id, &c.Losses, &c.NoKill); err != nil {
			return nil, fmt.Errorf("scan concord loss count: %w", err)
		}
		out[id] = c
	}
	return out, rows.Err()
}

// ConcordLoss is one ship lost to CONCORD and the kill it was the price of.
// SystemID, ShipTypeID and TotalValue are 0 when the killmail itself is not
// stored; KillID and KillShipTypeID are 0 when no kill was found.
type ConcordLoss struct {
	KillmailID     int64
	Time           time.Time
	SystemID       int32
	ShipTypeID     int32
	TotalValue     float64
	KillID         int64
	KillShipTypeID int32
}

// ConcordLosses returns up to limit of the character's losses to CONCORD
// since the cutoff, newest first, each with the first kill they took part in
// during the threat.ConcordWindow before it (the ship, not the pod after it).
func (s *Store) ConcordLosses(ctx context.Context, characterID int64, since time.Time, limit int) ([]ConcordLoss, error) {
	if characterID <= 0 || limit <= 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT c.killmail_id, c.killmail_time, coalesce(l.solar_system_id, 0), coalesce(l.victim_ship_type_id, 0),
		       coalesce(l.total_value, 0), coalesce(v.killmail_id, 0), coalesce(v.victim_ship_type_id, 0)
		  FROM concord_kills c
		  LEFT JOIN killmails l ON l.killmail_id = c.killmail_id
		  LEFT JOIN LATERAL (
		       SELECT k.killmail_id, k.victim_ship_type_id
		         FROM killmail_attackers a JOIN killmails k ON k.killmail_id = a.killmail_id
		        WHERE a.character_id = c.character_id
		          AND a.killmail_time >= c.killmail_time - $4::float8 * interval '1 second'
		          AND a.killmail_time <= c.killmail_time
		        ORDER BY a.killmail_time, k.killmail_id LIMIT 1) v ON true
		 WHERE c.character_id = $1 AND c.killmail_time >= $2
		 ORDER BY c.killmail_time DESC, c.killmail_id DESC LIMIT $3`, characterID, since, limit, threat.ConcordWindow.Seconds())
	if err != nil {
		return nil, fmt.Errorf("concord losses: %w", err)
	}
	defer rows.Close()
	var out []ConcordLoss
	for rows.Next() {
		var l ConcordLoss
		if err := rows.Scan(&l.KillmailID, &l.Time, &l.SystemID, &l.ShipTypeID, &l.TotalValue, &l.KillID, &l.KillShipTypeID); err != nil {
			return nil, fmt.Errorf("scan concord loss: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
