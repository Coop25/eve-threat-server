package store

import (
	"context"
	"fmt"
	"time"
)

// Loss is a kill where the capsuleer was the victim.
type Loss struct {
	KillmailID    int64
	Time          time.Time
	SystemID      int32
	ShipTypeID    int32
	AttackerCount int
	TotalValue    float64
}

// lossesSQL reads a character's losses. The victim_character_id <> 0 term
// matches the partial victim index, so even a generic plan (which does not
// know $1) can use it.
const lossesSQL = `SELECT killmail_id, killmail_time, solar_system_id, victim_ship_type_id, attacker_count, total_value
	FROM killmails WHERE victim_character_id = $1 AND victim_character_id <> 0 AND killmail_time >= $2
	ORDER BY killmail_time DESC LIMIT $3`

// LossesSince returns up to limit of the character's losses since the
// cutoff, newest first. An id of 0 or less (no character, e.g. a structure)
// returns nil.
func (s *Store) LossesSince(ctx context.Context, characterID int64, since time.Time, limit int) ([]Loss, error) {
	if characterID <= 0 || limit <= 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, lossesSQL, characterID, since, limit)
	if err != nil {
		return nil, fmt.Errorf("losses: %w", err)
	}
	defer rows.Close()
	var out []Loss
	for rows.Next() {
		var l Loss
		if err := rows.Scan(&l.KillmailID, &l.Time, &l.SystemID, &l.ShipTypeID, &l.AttackerCount, &l.TotalValue); err != nil {
			return nil, fmt.Errorf("scan loss: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
