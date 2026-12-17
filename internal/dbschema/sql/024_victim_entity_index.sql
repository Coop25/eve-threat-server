-- Losses by corporation and alliance, for the History map's corporation and
-- alliance filter (attackers already have these indexes). Plain
-- (transactional) builds, as in 013. Partial: no corporation or alliance is
-- never searched for.
CREATE INDEX IF NOT EXISTS killmails_victim_corp_idx ON killmails (victim_corporation_id, killmail_time)
    WHERE victim_corporation_id <> 0;
CREATE INDEX IF NOT EXISTS killmails_victim_alliance_idx ON killmails (victim_alliance_id, killmail_time)
    WHERE victim_alliance_id <> 0;

-- Name search for the same filter: prefix matches on the lower-cased name.
CREATE INDEX IF NOT EXISTS entities_name_lower_idx ON entities (lower(name) text_pattern_ops);
