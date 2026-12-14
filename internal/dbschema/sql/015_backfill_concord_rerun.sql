-- concord_checked: the day was backfilled with its CONCORD kills kept in
-- concord_kills (migration 014). Days finished before that are false, so
-- the backfill fetches them once more, in the background: they stay 'done'
-- (no coverage hole) while they wait, and a re-run that fails leaves them
-- 'done'. That fills concord_kills and labels the ganks whose CONCORD kill
-- fell after midnight UTC.
ALTER TABLE backfill_days ADD COLUMN IF NOT EXISTS concord_checked BOOLEAN NOT NULL DEFAULT false;
