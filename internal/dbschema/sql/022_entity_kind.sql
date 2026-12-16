-- Corporations and alliances share the entities table; kind tells them apart
-- ('corporation', 'alliance', or '' when not known). New rows get it from
-- whoever saves them; existing rows are classified once from the capsuleer
-- cache, then from attackers (indexed lookups, for the rest only).
ALTER TABLE entities ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT '';

UPDATE entities e SET kind = 'alliance'
  FROM (SELECT DISTINCT alliance_id AS id FROM characters WHERE alliance_id <> 0) c
 WHERE e.id = c.id AND e.kind = '';

UPDATE entities e SET kind = 'corporation'
  FROM (SELECT DISTINCT corporation_id AS id FROM characters WHERE corporation_id <> 0) c
 WHERE e.id = c.id AND e.kind = '';

UPDATE entities e SET kind = 'alliance'
 WHERE e.kind = '' AND EXISTS (SELECT 1 FROM killmail_attackers a WHERE a.alliance_id = e.id);

UPDATE entities e SET kind = 'corporation'
 WHERE e.kind = '' AND EXISTS (SELECT 1 FROM killmail_attackers a WHERE a.corporation_id = e.id);
