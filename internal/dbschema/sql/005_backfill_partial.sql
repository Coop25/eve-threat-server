-- A backfill day can finish with some killmails skipped (unparseable). It is
-- recorded as 'partial', not 'done', with the number skipped.

ALTER TABLE backfill_days ADD COLUMN IF NOT EXISTS skipped_count INTEGER NOT NULL DEFAULT 0;

ALTER TABLE backfill_days DROP CONSTRAINT IF EXISTS backfill_days_status_check;
ALTER TABLE backfill_days ADD CONSTRAINT backfill_days_status_check
    CHECK (status IN ('pending', 'done', 'unavailable', 'failed', 'partial'));
