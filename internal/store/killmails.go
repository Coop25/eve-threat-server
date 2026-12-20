package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/threat"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// MaxUpsertBatch is the most killmails one UpsertKillmails call accepts.
const MaxUpsertBatch = 1000

// AttackerKill is one attacker's participation in a killmail.
type AttackerKill struct {
	CharacterID int64
	Killmail    killmail.Killmail // Attackers is not populated
	ShipTypeID  int32             // the attacker's own ship
}

// EntityKill is a killmail that a corporation or alliance took part in.
type EntityKill struct {
	CorporationID, AllianceID int64
	Killmail                  killmail.Killmail // Attackers is not populated
}

const upsertSQL = `
INSERT INTO killmails (killmail_id, hash, killmail_time, solar_system_id,
    victim_character_id, victim_corporation_id, victim_alliance_id, victim_ship_type_id,
    attacker_count, labels, npc, solo, awox, total_value, labels_source, updated_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15, now())
ON CONFLICT (killmail_id) DO UPDATE SET
    hash = EXCLUDED.hash,
    killmail_time = EXCLUDED.killmail_time,
    solar_system_id = EXCLUDED.solar_system_id,
    victim_character_id = EXCLUDED.victim_character_id,
    victim_corporation_id = EXCLUDED.victim_corporation_id,
    victim_alliance_id = EXCLUDED.victim_alliance_id,
    victim_ship_type_id = EXCLUDED.victim_ship_type_id,
    attacker_count = EXCLUDED.attacker_count,
    labels = EXCLUDED.labels,
    npc = EXCLUDED.npc,
    solo = EXCLUDED.solo,
    awox = EXCLUDED.awox,
    total_value = EXCLUDED.total_value,
    labels_source = EXCLUDED.labels_source,
    updated_at = now()
WHERE NOT (EXCLUDED.labels_source = 'archive' AND killmails.labels_source IN ('live','enriched'))
  AND (killmails.hash, killmails.killmail_time, killmails.solar_system_id,
       killmails.victim_character_id, killmails.victim_corporation_id, killmails.victim_alliance_id,
       killmails.victim_ship_type_id, killmails.attacker_count, killmails.labels, killmails.npc,
       killmails.solo, killmails.awox, killmails.total_value, killmails.labels_source)
      IS DISTINCT FROM
      (EXCLUDED.hash, EXCLUDED.killmail_time, EXCLUDED.solar_system_id,
       EXCLUDED.victim_character_id, EXCLUDED.victim_corporation_id, EXCLUDED.victim_alliance_id,
       EXCLUDED.victim_ship_type_id, EXCLUDED.attacker_count, EXCLUDED.labels, EXCLUDED.npc,
       EXCLUDED.solo, EXCLUDED.awox, EXCLUDED.total_value, EXCLUDED.labels_source)
RETURNING killmail_id`

// UpsertKillmails inserts or updates killmails (at most MaxUpsertBatch) in one
// transaction and returns the IDs whose stored row was inserted or updated.
// An archive write over a live or enriched row is skipped in SQL, and so is a
// re-upsert whose stored columns are identical; neither is reported as changed
// and neither touches updated_at or the attacker rows. Duplicate IDs in one
// call are collapsed, the last one winning. Attackers are only rewritten when
// the killmail columns changed.
func (s *Store) UpsertKillmails(ctx context.Context, kms []killmail.Killmail) ([]int64, error) {
	if len(kms) == 0 {
		return nil, nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	changed, err := UpsertKillmailsTx(ctx, tx, kms)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	return changed, nil
}

// UpsertKillmailsTx is the core of UpsertKillmails, running inside a
// caller-provided transaction (for example together with a checkpoint write).
func UpsertKillmailsTx(ctx context.Context, tx pgx.Tx, kms []killmail.Killmail) ([]int64, error) {
	if len(kms) > MaxUpsertBatch {
		return nil, fmt.Errorf("upsert killmails: %d exceeds batch limit %d", len(kms), MaxUpsertBatch)
	}
	kms = dedupeLast(kms)
	batch := &pgx.Batch{}
	for _, k := range kms {
		labels := k.Labels
		if labels == nil {
			labels = []string{}
		}
		batch.Queue(upsertSQL, k.ID, k.Hash, k.Time, k.SystemID,
			k.Victim.CharacterID, k.Victim.CorporationID, k.Victim.AllianceID, k.Victim.ShipTypeID,
			k.AttackerCount, labels, k.NPC, k.Solo, k.Awox, k.TotalValue, string(k.LabelSource))
	}
	br := tx.SendBatch(ctx, batch)
	var changed []int64
	var changedKms []killmail.Killmail
	for _, k := range kms {
		var id int64
		err := br.QueryRow().Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			continue // skipped by the no-downgrade rule
		}
		if err != nil {
			_ = br.Close()
			return nil, fmt.Errorf("upsert killmail %d: %w", k.ID, err)
		}
		changed = append(changed, id)
		changedKms = append(changedKms, k)
	}
	if err := br.Close(); err != nil {
		return nil, fmt.Errorf("upsert killmails: %w", err)
	}
	var concord []killmail.ConcordKill
	for _, k := range kms {
		if k.Concord {
			concord = append(concord, killmail.ConcordKill{KillmailID: k.ID, CharacterID: k.Victim.CharacterID, Time: k.Time})
		}
	}
	if err := saveConcordKills(ctx, tx, concord); err != nil {
		return nil, err
	}
	if len(changed) == 0 {
		return nil, nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM killmail_attackers WHERE killmail_id = ANY($1)`, changed); err != nil {
		return nil, fmt.Errorf("clear attackers: %w", err)
	}
	var rows [][]any
	for _, k := range changedKms {
		for _, a := range k.Attackers {
			rows = append(rows, []any{k.ID, k.Time, a.CharacterID, a.CorporationID, a.AllianceID, a.ShipTypeID, a.FinalBlow})
		}
	}
	if len(rows) > 0 {
		_, err := tx.CopyFrom(ctx, pgx.Identifier{"killmail_attackers"},
			[]string{"killmail_id", "killmail_time", "character_id", "corporation_id", "alliance_id", "ship_type_id", "final_blow"},
			pgx.CopyFromRows(rows))
		if err != nil {
			return nil, fmt.Errorf("copy attackers: %w", err)
		}
	}
	if err := refreshAffiliationsTx(ctx, tx, changedKms); err != nil {
		return nil, err
	}
	return changed, nil
}

// refreshAffiliationsSQL moves cached characters to the corporation and
// alliance a killmail shows them in, when that killmail is newer than their
// last affiliation check, and restarts their affiliation TTL from the kill
// time. Characters the cache does not know are left alone: a killmail carries
// no names.
const refreshAffiliationsSQL = `
UPDATE characters c
   SET corporation_id = u.corp, alliance_id = u.alliance, affiliation_checked_at = u.at
  FROM unnest($1::bigint[], $2::bigint[], $3::bigint[], $4::timestamptz[]) AS u(id, corp, alliance, at)
 WHERE c.id = u.id AND c.affiliation_checked_at < u.at`

// refreshAffiliationsTx applies the affiliations the killmails show for
// their victims and attackers, keeping each character's newest one.
func refreshAffiliationsTx(ctx context.Context, tx pgx.Tx, kms []killmail.Killmail) error {
	type aff struct {
		corp, alliance int64
		at             time.Time
	}
	latest := map[int64]aff{}
	note := func(char, corp, alliance int64, at time.Time) {
		if char == 0 || corp == 0 {
			return
		}
		if cur, ok := latest[char]; !ok || at.After(cur.at) {
			latest[char] = aff{corp, alliance, at}
		}
	}
	for _, k := range kms {
		note(k.Victim.CharacterID, k.Victim.CorporationID, k.Victim.AllianceID, k.Time)
		for _, a := range k.Attackers {
			note(a.CharacterID, a.CorporationID, a.AllianceID, k.Time)
		}
	}
	if len(latest) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(latest))
	corps := make([]int64, 0, len(latest))
	alliances := make([]int64, 0, len(latest))
	ats := make([]time.Time, 0, len(latest))
	for id, a := range latest {
		ids, corps, alliances, ats = append(ids, id), append(corps, a.corp), append(alliances, a.alliance), append(ats, a.at)
	}
	if _, err := tx.Exec(ctx, refreshAffiliationsSQL, ids, corps, alliances, ats); err != nil {
		return fmt.Errorf("refresh affiliations: %w", err)
	}
	return nil
}

// dedupeLast keeps the last killmail for each ID, in first-seen order.
func dedupeLast(kms []killmail.Killmail) []killmail.Killmail {
	idx := make(map[int64]int, len(kms))
	out := make([]killmail.Killmail, 0, len(kms))
	for _, k := range kms {
		if i, ok := idx[k.ID]; ok {
			out[i] = k
			continue
		}
		idx[k.ID] = len(out)
		out = append(out, k)
	}
	return out
}

const killmailCols = `k.killmail_id, k.hash, k.killmail_time, k.solar_system_id,
    k.victim_character_id, k.victim_corporation_id, k.victim_alliance_id, k.victim_ship_type_id,
    k.attacker_count, k.labels, k.npc, k.solo, k.awox, k.total_value, k.labels_source`

func scanKillmail(row pgx.Rows, extra ...any) (killmail.Killmail, error) {
	var k killmail.Killmail
	var src string
	dest := append([]any{&k.ID, &k.Hash, &k.Time, &k.SystemID,
		&k.Victim.CharacterID, &k.Victim.CorporationID, &k.Victim.AllianceID, &k.Victim.ShipTypeID,
		&k.AttackerCount, &k.Labels, &k.NPC, &k.Solo, &k.Awox, &k.TotalValue, &src}, extra...)
	if err := row.Scan(dest...); err != nil {
		return k, err
	}
	k.LabelSource = killmail.LabelSource(src)
	return k, nil
}

// AttackerKillsSince returns, for each given character, every kill since the
// cutoff they took part in, with their own ship type.
func (s *Store) AttackerKillsSince(ctx context.Context, characterIDs []int64, since time.Time) ([]AttackerKill, error) {
	if len(characterIDs) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+killmailCols+`, a.character_id, a.ship_type_id
        FROM killmail_attackers a JOIN killmails k USING (killmail_id)
        WHERE a.character_id = ANY($1) AND a.killmail_time >= $2
        ORDER BY a.killmail_time DESC`, characterIDs, since)
	if err != nil {
		return nil, fmt.Errorf("attacker kills: %w", err)
	}
	defer rows.Close()
	var out []AttackerKill
	for rows.Next() {
		var ak AttackerKill
		k, err := scanKillmail(rows, &ak.CharacterID, &ak.ShipTypeID)
		if err != nil {
			return nil, fmt.Errorf("scan attacker kill: %w", err)
		}
		ak.Killmail = k
		out = append(out, ak)
	}
	return out, rows.Err()
}

// EntityKillsSince returns one row per killmail per corporation or alliance
// that took part in it, since the cutoff.
func (s *Store) EntityKillsSince(ctx context.Context, corpIDs, allianceIDs []int64, since time.Time) ([]EntityKill, error) {
	if len(corpIDs) == 0 && len(allianceIDs) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `
        SELECT `+killmailCols+`, e.corporation_id, e.alliance_id FROM (
            SELECT DISTINCT killmail_id, corporation_id, 0::bigint AS alliance_id
              FROM killmail_attackers
             WHERE corporation_id = ANY($1) AND killmail_time >= $3
            UNION ALL
            SELECT DISTINCT killmail_id, 0::bigint, alliance_id
              FROM killmail_attackers
             WHERE alliance_id = ANY($2) AND killmail_time >= $3
        ) e JOIN killmails k USING (killmail_id)
        ORDER BY k.killmail_time DESC`, corpIDs, allianceIDs, since)
	if err != nil {
		return nil, fmt.Errorf("entity kills: %w", err)
	}
	defer rows.Close()
	var out []EntityKill
	for rows.Next() {
		var ek EntityKill
		k, err := scanKillmail(rows, &ek.CorporationID, &ek.AllianceID)
		if err != nil {
			return nil, fmt.Errorf("scan entity kill: %w", err)
		}
		ek.Killmail = k
		out = append(out, ek)
	}
	return out, rows.Err()
}

// EntityActivityCounts is a corporation's or alliance's distinct killmails
// since a cutoff and how many of them are labelled "ganked".
type EntityActivityCounts struct{ Kills, Ganks int }

// EntityActivitySince counts, per corporation and alliance, the distinct
// killmails they took part in since the cutoff and the ganked ones. It
// aggregates in SQL, so no killmail rows are transferred. IDs of 0 ("none")
// are ignored. Corporation and alliance IDs share one result map; EVE entity
// IDs do not collide between the two.
func (s *Store) EntityActivitySince(ctx context.Context, corpIDs, allianceIDs []int64, since time.Time) (map[int64]EntityActivityCounts, error) {
	corpIDs, allianceIDs = nonZero(corpIDs), nonZero(allianceIDs)
	out := map[int64]EntityActivityCounts{}
	if len(corpIDs) == 0 && len(allianceIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `
        SELECT a.corporation_id AS id, count(DISTINCT a.killmail_id),
               count(DISTINCT a.killmail_id) FILTER (WHERE 'ganked' = ANY(k.labels))
          FROM killmail_attackers a JOIN killmails k USING (killmail_id)
         WHERE a.corporation_id = ANY($1) AND a.killmail_time >= $3
         GROUP BY a.corporation_id
        UNION ALL
        SELECT a.alliance_id, count(DISTINCT a.killmail_id),
               count(DISTINCT a.killmail_id) FILTER (WHERE 'ganked' = ANY(k.labels))
          FROM killmail_attackers a JOIN killmails k USING (killmail_id)
         WHERE a.alliance_id = ANY($2) AND a.killmail_time >= $3
         GROUP BY a.alliance_id`, corpIDs, allianceIDs, since)
	if err != nil {
		return nil, fmt.Errorf("entity activity: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var c EntityActivityCounts
		if err := rows.Scan(&id, &c.Kills, &c.Ganks); err != nil {
			return nil, fmt.Errorf("scan entity activity: %w", err)
		}
		out[id] = c
	}
	return out, rows.Err()
}

// EntityGankersSince returns, per corporation and alliance, the distinct
// characters who were in it (at the time of the kill) on a killmail labelled
// "ganked" since the cutoff. Only entities with gankers are in the map. IDs
// of 0 are ignored; corporation and alliance IDs share the map.
func (s *Store) EntityGankersSince(ctx context.Context, corpIDs, allianceIDs []int64, since time.Time) (map[int64][]int64, error) {
	corpIDs, allianceIDs = nonZero(corpIDs), nonZero(allianceIDs)
	out := map[int64][]int64{}
	if len(corpIDs) == 0 && len(allianceIDs) == 0 {
		return out, nil
	}
	// The predicate matches killmails_ganked_time_idx word for word.
	rows, err := s.pool.Query(ctx, `
        WITH g AS (
            SELECT a.character_id, a.corporation_id, a.alliance_id
              FROM killmails k JOIN killmail_attackers a USING (killmail_id)
             WHERE 'ganked' = ANY(k.labels) AND k.killmail_time >= $3
               AND a.character_id <> 0
               AND (a.corporation_id = ANY($1) OR a.alliance_id = ANY($2)))
        SELECT corporation_id, array_agg(DISTINCT character_id) FROM g
         WHERE corporation_id = ANY($1) GROUP BY corporation_id
        UNION ALL
        SELECT alliance_id, array_agg(DISTINCT character_id) FROM g
         WHERE alliance_id = ANY($2) GROUP BY alliance_id`, corpIDs, allianceIDs, since)
	if err != nil {
		return nil, fmt.Errorf("entity gankers: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var chars []int64
		if err := rows.Scan(&id, &chars); err != nil {
			return nil, fmt.Errorf("scan entity gankers: %w", err)
		}
		out[id] = chars
	}
	return out, rows.Err()
}

func nonZero(ids []int64) []int64 {
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id != 0 {
			out = append(out, id)
		}
	}
	return out
}

// DeleteKillsBefore removes killmails older than t (attackers cascade) and
// returns how many killmails were deleted.
func (s *Store) DeleteKillsBefore(ctx context.Context, t time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM killmails WHERE killmail_time < $1`, t)
	if err != nil {
		return 0, fmt.Errorf("delete kills: %w", err)
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM concord_kills WHERE killmail_time < $1`, t); err != nil {
		return 0, fmt.Errorf("delete concord kills: %w", err)
	}
	return tag.RowsAffected(), nil
}

// SaveConcordKills records CONCORD kills from a daily archive. A kill
// already recorded is left alone.
func (s *Store) SaveConcordKills(ctx context.Context, kills []killmail.ConcordKill) error {
	return saveConcordKills(ctx, s.pool, kills)
}

// execer runs a statement: the pool or a transaction.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func saveConcordKills(ctx context.Context, db execer, kills []killmail.ConcordKill) error {
	if len(kills) == 0 {
		return nil
	}
	ids := make([]int64, len(kills))
	chars := make([]int64, len(kills))
	times := make([]time.Time, len(kills))
	for i, k := range kills {
		ids[i], chars[i], times[i] = k.KillmailID, k.CharacterID, k.Time
	}
	_, err := db.Exec(ctx, `
        INSERT INTO concord_kills (killmail_id, character_id, killmail_time)
        SELECT * FROM unnest($1::bigint[], $2::bigint[], $3::timestamptz[])
        ON CONFLICT (killmail_id) DO NOTHING`, ids, chars, times)
	if err != nil {
		return fmt.Errorf("save concord kills: %w", err)
	}
	return nil
}

// MarkMidnightGanks adds "ganked" to the highsec archive kills in the
// gank window before either midnight of day (UTC) that one of their
// attackers paid for with a CONCORD kill. Those are the kills whose CONCORD
// kill can fall in the neighbouring day's file, which the in-memory check
// of one day never sees. Run it after a day's kills and CONCORD kills are
// stored: whichever of two neighbouring days is loaded second closes the
// gap. It returns how many kills it marked.
func (s *Store) MarkMidnightGanks(ctx context.Context, day time.Time, window time.Duration) (int64, error) {
	start := day.UTC().Truncate(24 * time.Hour)
	end := start.Add(24 * time.Hour)
	tag, err := s.pool.Exec(ctx, `
        UPDATE killmails k SET labels = array_append(k.labels, 'ganked'), updated_at = now()
         WHERE k.labels_source = 'archive'
           AND ((k.killmail_time >= $1 AND k.killmail_time < $2) OR (k.killmail_time >= $3 AND k.killmail_time < $4))
           AND 'loc:highsec' = ANY(k.labels) AND NOT 'ganked' = ANY(k.labels)
           AND EXISTS (
               SELECT 1 FROM killmail_attackers a
                 JOIN concord_kills c ON c.character_id = a.character_id
                WHERE a.killmail_id = k.killmail_id AND a.character_id <> 0
                  AND c.killmail_time >= k.killmail_time
                  AND c.killmail_time <= k.killmail_time + $5::float8 * interval '1 second')`,
		start.Add(-window), start, end.Add(-window), end, window.Seconds())
	if err != nil {
		return 0, fmt.Errorf("mark midnight ganks: %w", err)
	}
	return tag.RowsAffected(), nil
}

// YearMonth is a calendar month (UTC).
type YearMonth struct{ Year, Month int }

// EnrichedLabels is zKill's own label data for one killmail.
type EnrichedLabels struct {
	KillmailID      int64
	Labels          []string
	NPC, Solo, Awox bool
	TotalValue      float64
}

// ArchiveMonthsForCharacters returns, per character, the distinct (UTC) months
// of their attacker kills since the cutoff that still have archive labels.
func (s *Store) ArchiveMonthsForCharacters(ctx context.Context, ids []int64, since time.Time) (map[int64][]YearMonth, error) {
	out := map[int64][]YearMonth{}
	ids = nonZero(ids)
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `
        SELECT DISTINCT a.character_id,
               extract(year FROM k.killmail_time AT TIME ZONE 'UTC')::int,
               extract(month FROM k.killmail_time AT TIME ZONE 'UTC')::int
          FROM killmail_attackers a JOIN killmails k USING (killmail_id)
         WHERE a.character_id = ANY($1) AND k.killmail_time >= $2 AND k.labels_source = 'archive'
         ORDER BY 1, 2 DESC, 3 DESC`, ids, since)
	if err != nil {
		return nil, fmt.Errorf("archive months: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var ym YearMonth
		if err := rows.Scan(&id, &ym.Year, &ym.Month); err != nil {
			return nil, fmt.Errorf("scan archive month: %w", err)
		}
		out[id] = append(out[id], ym)
	}
	return out, rows.Err()
}

// ApplyEnrichedLabels copies zKill's labels onto archive rows only (never
// live or enriched ones) and marks them enriched. It returns the distinct
// attacker character IDs of the rows it changed.
func (s *Store) ApplyEnrichedLabels(ctx context.Context, items []EnrichedLabels) ([]int64, error) {
	if len(items) == 0 {
		return nil, nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	batch := &pgx.Batch{}
	for _, it := range items {
		labels := it.Labels
		if labels == nil {
			labels = []string{}
		}
		batch.Queue(`UPDATE killmails SET labels=$2, npc=$3, solo=$4, awox=$5, total_value=$6,
                labels_source='enriched', updated_at=now()
            WHERE killmail_id=$1 AND labels_source='archive' RETURNING killmail_id`,
			it.KillmailID, labels, it.NPC, it.Solo, it.Awox, it.TotalValue)
	}
	br := tx.SendBatch(ctx, batch)
	var changed []int64
	for range items {
		var id int64
		err := br.QueryRow().Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			_ = br.Close()
			return nil, fmt.Errorf("apply enriched labels: %w", err)
		}
		changed = append(changed, id)
	}
	if err := br.Close(); err != nil {
		return nil, fmt.Errorf("apply enriched labels: %w", err)
	}
	var chars []int64
	if len(changed) > 0 {
		rows, err := tx.Query(ctx, `SELECT DISTINCT character_id FROM killmail_attackers
            WHERE killmail_id = ANY($1) AND character_id <> 0 ORDER BY 1`, changed)
		if err != nil {
			return nil, fmt.Errorf("changed characters: %w", err)
		}
		chars, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return nil, fmt.Errorf("changed characters: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	return chars, nil
}

// LabelMatchRate estimates how well the archive label heuristics would have
// done, using live rows (whose zKill labels are exact) since the cutoff. For
// each live row it recomputes "ganked" (highsec rows only: an attacker of the
// kill was the victim of an NPC-only highsec kill, that is a CONCORD kill, up
// to 10 minutes after it) and "padding" (the victim ship's group is a padding
// group), and reports the fraction of rows where the recomputed presence
// equals the live label's presence. nGanked is the number of highsec live
// rows behind the ganked rate and nPadding the number of live rows behind the
// padding rate; a rate is 0 when it has no rows.
func (s *Store) LabelMatchRate(ctx context.Context, since time.Time) (ganked, padding float64, nGanked, nPadding int, err error) {
	groups := make([]int32, 0, len(threat.PaddingVictimGroups))
	for g, ok := range threat.PaddingVictimGroups {
		if ok {
			groups = append(groups, g)
		}
	}
	var gankMatch, padMatch int
	err = s.pool.QueryRow(ctx, `
        WITH live AS (
            SELECT k.killmail_id, k.killmail_time,
                   'loc:highsec' = ANY(k.labels) AS highsec,
                   'ganked' = ANY(k.labels) AS live_ganked,
                   'padding' = ANY(k.labels) AS live_padding,
                   COALESCE(st.group_id = ANY($2::int[]), false) AS calc_padding
              FROM killmails k LEFT JOIN ship_types st ON st.type_id = k.victim_ship_type_id
             WHERE k.labels_source = 'live' AND k.killmail_time >= $1
        ), calc AS (
            SELECT l.*, EXISTS (
                SELECT 1 FROM killmail_attackers a
                  JOIN killmails c ON c.victim_character_id = a.character_id
                 WHERE a.killmail_id = l.killmail_id AND a.character_id <> 0
                   AND c.npc AND 'loc:highsec' = ANY(c.labels)
                   AND c.killmail_time >= l.killmail_time
                   AND c.killmail_time <= l.killmail_time + interval '10 minutes') AS calc_ganked
              FROM live l
        )
        SELECT count(*),
               count(*) FILTER (WHERE highsec),
               count(*) FILTER (WHERE highsec AND calc_ganked = live_ganked),
               count(*) FILTER (WHERE calc_padding = live_padding)
          FROM calc`, since, groups).Scan(&nPadding, &nGanked, &gankMatch, &padMatch)
	if err != nil {
		return 0, 0, 0, 0, fmt.Errorf("label match rate: %w", err)
	}
	if nGanked > 0 {
		ganked = float64(gankMatch) / float64(nGanked)
	}
	if nPadding > 0 {
		padding = float64(padMatch) / float64(nPadding)
	}
	return ganked, padding, nGanked, nPadding, nil
}
