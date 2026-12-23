package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const untaggedImportSQL = `source_type = 'youtube' AND youtube_takeout_at IS NOT NULL
 AND COALESCE(tag, '') = '' AND (BTRIM(COALESCE(title,'')) <> '' OR BTRIM(COALESCE(summary_text,'')) <> '')`

type UntaggedImport struct {
	ID             uuid.UUID
	UpdatedAt      time.Time
	Title, Summary string
}

var ErrTagLimit = errors.New("import tag rate limit reached")

// ReserveImports commits a slot before contacting Gemini. Leave a longer
// cooldown on any failure, even if the request is cancelled or a replica exits.
func (r *EntryRepository) ReserveImports(ctx context.Context, start, end time.Time, limit int) ([]UntaggedImport, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	res, err := tx.Exec(ctx, `UPDATE import_tag_limit
 SET next_at = statement_timestamp() + interval '15 minutes',
     attempts = (ARRAY[statement_timestamp()] || attempts)[1:10]
 WHERE next_at <= statement_timestamp()
   AND (attempts[10] IS NULL OR attempts[10] <= statement_timestamp() - interval '24 hours')`)
	if err != nil {
		return nil, err
	}
	if res.RowsAffected() == 0 {
		return nil, ErrTagLimit
	}
	rows, err := tx.Query(ctx, `SELECT id, updated_at, COALESCE(title,''), COALESCE(summary_text,'') FROM entries
 WHERE `+untaggedImportSQL+` AND `+activityTimeSQL+` >= $1 AND `+activityTimeSQL+` < $2
 ORDER BY `+activityTimeSQL+` DESC, id DESC LIMIT $3`, start, end, limit)
	if err != nil {
		return nil, err
	}
	videos, err := pgx.CollectRows(rows, pgx.RowToStructByPos[UntaggedImport])
	if err != nil || len(videos) == 0 {
		return nil, err
	}
	return videos, tx.Commit(ctx)
}

// ApplyImportTags only changes unchanged, still untagged entries. The update
// trigger advances updated_at on every edit, including activity time changes.
func (r *EntryRepository) ApplyImportTags(ctx context.Context, videos []UntaggedImport, tags []string) (int, error) {
	if len(videos) != len(tags) {
		return 0, errors.New("incomplete import tags")
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	count := 0
	for i, v := range videos {
		res, err := tx.Exec(ctx, `UPDATE entries SET tag=$3 WHERE id=$1 AND updated_at=$2 AND `+untaggedImportSQL, v.ID, v.UpdatedAt, tags[i])
		if err != nil {
			return 0, err
		}
		count += int(res.RowsAffected())
	}
	_, err = tx.Exec(ctx, `UPDATE import_tag_limit SET next_at = attempts[1] + interval '30 seconds'`)
	if err != nil {
		return 0, err
	}
	return count, tx.Commit(ctx)
}
