-- Live ingest bookkeeping: the R2Z2 checkpoint, coverage gaps and the days
-- queued for backfill from the daily archives.

CREATE TABLE IF NOT EXISTS ingest_state (
    id              SMALLINT PRIMARY KEY CHECK (id = 1),
    seq             BIGINT,
    last_success_at TIMESTAMPTZ,
    last_error      TEXT,
    banned          BOOLEAN NOT NULL DEFAULT false,
    ban_reason      TEXT,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS ingest_gaps (
    id          BIGSERIAL PRIMARY KEY,
    gap_start   TIMESTAMPTZ NOT NULL,
    gap_end     TIMESTAMPTZ NOT NULL,
    detected_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    resolved_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS ingest_gaps_open_idx ON ingest_gaps (gap_start) WHERE resolved_at IS NULL;

CREATE TABLE IF NOT EXISTS backfill_days (
    day             DATE PRIMARY KEY,
    status          TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'done', 'unavailable', 'failed')),
    attempts        INTEGER NOT NULL DEFAULT 0,
    killmail_count  INTEGER NOT NULL DEFAULT 0,
    last_attempt_at TIMESTAMPTZ
);
