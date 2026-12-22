-- +goose Up
-- Keep the two stages independently cancellable by the existing editor.
ALTER TABLE entries
    ADD COLUMN enrichment_backfill BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN summary_backfill BOOLEAN NOT NULL DEFAULT FALSE;

-- An ordinary capture should not have to scan the entire imported backlog.
CREATE INDEX idx_entries_enrichment_queue ON entries (enrichment_backfill, created_at, id)
    WHERE enrichment_status IN ('pending', 'processing');
CREATE INDEX idx_entries_summary_queue ON entries (summary_backfill, created_at, id)
    WHERE summary_status IN ('pending', 'processing') AND enrichment_status = 'ok';

-- One gate for all replicas and both providers. Starting or resuming a run
-- never resets the deadline left by the previous claim.
CREATE TABLE youtube_backfill (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    paused BOOLEAN NOT NULL DEFAULT FALSE,
    limited BOOLEAN NOT NULL DEFAULT FALSE,
    next_at TIMESTAMPTZ NOT NULL DEFAULT '-infinity',
    total INTEGER NOT NULL DEFAULT 0
);
INSERT INTO youtube_backfill DEFAULT VALUES;

-- +goose Down
DROP TABLE youtube_backfill;
ALTER TABLE entries DROP COLUMN summary_backfill, DROP COLUMN enrichment_backfill;
