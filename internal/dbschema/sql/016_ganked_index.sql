-- Ganked kills only, for "this corp or alliance has had gankers in it":
-- ganks are a small share of all kills, so the lookup starts here and joins
-- the attackers by killmail instead of reading every kill of a big alliance.
CREATE INDEX IF NOT EXISTS killmails_ganked_time_idx ON killmails (killmail_time)
    WHERE 'ganked' = ANY(labels);
