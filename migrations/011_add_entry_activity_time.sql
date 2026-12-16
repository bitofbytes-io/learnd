-- +goose Up
ALTER TABLE entries
    ADD COLUMN occurred_at TIMESTAMPTZ,
    ADD COLUMN youtube_takeout_at TIMESTAMPTZ;

CREATE INDEX idx_entries_activity_time
    ON entries ((COALESCE(occurred_at, created_at)) DESC, id DESC);

-- Keep the original Takeout instant even if the displayed activity time is
-- corrected later. Canonical watch URLs are immutable in Learnd.
CREATE UNIQUE INDEX idx_entries_youtube_takeout_event
    ON entries (normalized_url, youtube_takeout_at)
    WHERE youtube_takeout_at IS NOT NULL;

-- +goose Down
DROP INDEX idx_entries_youtube_takeout_event;
DROP INDEX idx_entries_activity_time;
ALTER TABLE entries DROP COLUMN youtube_takeout_at, DROP COLUMN occurred_at;
