package store

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// KillFilter narrows map-counting kills to those a set of corporations and
// alliances took part in, for watching wars on the History map. The zero
// value matches every kill.
type KillFilter struct {
	Corporations, Alliances []int64
	// Between keeps only kills with the victim on one of the entities and
	// an attacker on another of them (a fight between them, not friendly
	// fire or third parties); otherwise any side counts.
	Between bool
}

// Empty says whether the filter matches every kill.
func (f KillFilter) Empty() bool { return len(f.Corporations) == 0 && len(f.Alliances) == 0 }

// Key is a stable text form of the filter for cache keys; "" when empty.
func (f KillFilter) Key() string {
	if f.Empty() {
		return ""
	}
	join := func(ids []int64) string {
		parts := make([]string, len(ids))
		for i, id := range ids {
			parts[i] = strconv.FormatInt(id, 10)
		}
		return strings.Join(parts, ",")
	}
	k := "c=" + join(f.Corporations) + ";a=" + join(f.Alliances)
	if f.Between {
		k += ";between"
	}
	return k
}

// killFilterSQL is a condition on killmails k for the filter, kills in
// [from, until) only; args are the SQL placeholders of from, until, the
// corporation IDs and the alliance IDs. "" when the filter is empty.
//
// Any side: the victim's corporation or alliance, or an attacker's, is one
// of them. Between: the victim is one of them and so is an attacker who is
// not in the victim's own corporation or alliance. Each side is a lookup on
// a per-entity index (the "<> 0" lets the partial victim indexes match a
// generic plan) instead of a check of every kill in the range.
func killFilterSQL(f KillFilter, from, until, corps, alliances string) string {
	if f.Empty() {
		return ""
	}
	inRange := ` AND killmail_time >= ` + from + ` AND killmail_time < ` + until
	victims := `
		    SELECT killmail_id FROM killmails
		     WHERE victim_corporation_id = ANY(` + corps + `) AND victim_corporation_id <> 0` + inRange + `
		    UNION
		    SELECT killmail_id FROM killmails
		     WHERE victim_alliance_id = ANY(` + alliances + `) AND victim_alliance_id <> 0` + inRange
	if f.Between {
		return ` AND k.killmail_id IN (` + victims + `) AND EXISTS (
		    SELECT 1 FROM killmail_attackers a
		     WHERE a.killmail_id = k.killmail_id
		       AND (a.corporation_id = ANY(` + corps + `) OR a.alliance_id = ANY(` + alliances + `))
		       AND a.corporation_id <> k.victim_corporation_id
		       AND (k.victim_alliance_id = 0 OR a.alliance_id <> k.victim_alliance_id))`
	}
	return ` AND k.killmail_id IN (` + victims + `
		    UNION
		    SELECT killmail_id FROM killmail_attackers WHERE corporation_id = ANY(` + corps + `)` + inRange + `
		    UNION
		    SELECT killmail_id FROM killmail_attackers WHERE alliance_id = ANY(` + alliances + `)` + inRange + `)`
}

// filterArgs appends the filter's corporation and alliance IDs to args when
// the filter is not empty (killFilterSQL then uses the next two
// placeholders); an empty filter adds none.
func filterArgs(f KillFilter, args ...any) []any {
	if f.Empty() {
		return args
	}
	corps, alliances := f.Corporations, f.Alliances
	if corps == nil {
		corps = []int64{} // an empty array, not NULL
	}
	if alliances == nil {
		alliances = []int64{}
	}
	return append(args, corps, alliances)
}

// EntityMatch is a corporation or alliance found by name.
type EntityMatch struct {
	ID   int64
	Name string
	Kind string // "corporation" or "alliance"
}

// SearchEntities finds cached corporations and alliances whose name starts
// with q (case ignored), exact matches first, then shorter names, at most
// limit.
func (s *Store) SearchEntities(ctx context.Context, q string, limit int) ([]EntityMatch, error) {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return nil, nil
	}
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q)
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, kind FROM entities
		 WHERE kind IN ('corporation', 'alliance') AND lower(name) LIKE $1 || '%'
		 ORDER BY lower(name) = $2 DESC, length(name), name, id
		 LIMIT $3`, esc, q, limit)
	if err != nil {
		return nil, fmt.Errorf("search entities: %w", err)
	}
	defer rows.Close()
	var out []EntityMatch
	for rows.Next() {
		var m EntityMatch
		if err := rows.Scan(&m.ID, &m.Name, &m.Kind); err != nil {
			return nil, fmt.Errorf("scan entity match: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
