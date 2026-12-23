-- +goose Up
-- One shared rate limit across replicas. Keep only the last ten attempts.
CREATE TABLE import_tag_limit (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    next_at TIMESTAMPTZ NOT NULL DEFAULT '-infinity',
    attempts TIMESTAMPTZ[] NOT NULL DEFAULT '{}'
);
INSERT INTO import_tag_limit DEFAULT VALUES;

-- +goose Down
DROP TABLE import_tag_limit;
