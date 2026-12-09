-- +goose Up
DROP TABLE IF EXISTS settings;

-- +goose Down
CREATE TABLE IF NOT EXISTS settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
