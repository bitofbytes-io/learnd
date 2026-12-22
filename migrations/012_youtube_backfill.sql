-- +goose Up
-- These jobs stay outside the ordinary queue, including for older workers.
CREATE INDEX idx_entries_enrichment_backfill ON entries (created_at, id)
    WHERE enrichment_status IN ('backfill_pending', 'backfill_processing');
CREATE INDEX idx_entries_summary_backfill ON entries (created_at, id)
    WHERE summary_status IN ('backfill_pending', 'backfill_processing') AND enrichment_status = 'ok';

-- One gate for all replicas and both providers. Starting or resuming a run
-- never resets the deadline left by the previous claim.
CREATE TABLE youtube_backfill (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    revision UUID NOT NULL DEFAULT gen_random_uuid(),
    last_claim_token UUID,
    paused BOOLEAN NOT NULL DEFAULT FALSE,
    limited BOOLEAN NOT NULL DEFAULT FALSE,
    next_at TIMESTAMPTZ NOT NULL DEFAULT '-infinity',
    total INTEGER NOT NULL DEFAULT 0
);
INSERT INTO youtube_backfill DEFAULT VALUES;

-- +goose Down
DROP TABLE youtube_backfill;
DROP INDEX idx_entries_summary_backfill;
DROP INDEX idx_entries_enrichment_backfill;
