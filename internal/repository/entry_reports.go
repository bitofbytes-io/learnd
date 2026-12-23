package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Tracked time is explicit time first, then a positive runtime estimate.
const trackedSecondsSQL = `CASE
	WHEN time_spent_seconds > 0 THEN time_spent_seconds
	WHEN runtime_seconds > 0 THEN runtime_seconds
	ELSE 0 END`

// ExportEntry is the CSV projection, including the key for the next page.
type ExportEntry struct {
	ID                                uuid.UUID
	ActivityAt                        time.Time
	SourceURL, Title, SourceType, Tag string
	TrackedSeconds                    int
	Quantity, Notes, Summary          string
	OccurredAt                        *time.Time
	CreatedAt                         time.Time
}

// ActivitySnapshot reads every page of an export from the same version of
// the journal, even if an entry's editable activity time changes mid-export.
type ActivitySnapshot struct {
	tx pgx.Tx
}

// BeginActivitySnapshot opens a read-only, repeatable-read transaction.
func (r *EntryRepository) BeginActivitySnapshot(ctx context.Context) (*ActivitySnapshot, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	return &ActivitySnapshot{tx: tx}, nil
}

// Close releases the read-only transaction; no data needs to be committed.
func (s *ActivitySnapshot) Close(ctx context.Context) {
	_ = s.tx.Rollback(ctx)
}

// ListActivityBetween returns up to limit entries with activity in [start, end),
// newest first, ordered by (activity time, id) so pages never skip or repeat an
// entry. Pass the last entry of the previous page as after, or nil to start.
func (s *ActivitySnapshot) ListActivityBetween(ctx context.Context, start, end time.Time, after *ExportEntry, limit int) ([]ExportEntry, error) {
	var afterActivityAt *time.Time
	var afterID *uuid.UUID
	if after != nil {
		afterActivityAt, afterID = &after.ActivityAt, &after.ID
	}

	query := `SELECT id, ` + activityTimeSQL + `, source_url, COALESCE(title,''), source_type,
		COALESCE(tag,''), ` + trackedSecondsSQL + `, COALESCE(quantity::text,''), COALESCE(notes,''),
		COALESCE(summary_text,''), occurred_at, created_at FROM entries
		WHERE ` + activityTimeSQL + ` >= $1 AND ` + activityTimeSQL + ` < $2
		  AND ($3::timestamptz IS NULL OR (` + activityTimeSQL + `, id) < ($3, $4::uuid))
		ORDER BY ` + activityTimeSQL + ` DESC, id DESC
		LIMIT $5`

	rows, err := s.tx.Query(ctx, query, start, end, afterActivityAt, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to list entries: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ExportEntry])
}

// TagAggregation represents aggregated stats for a tag
type TagAggregation struct {
	Tag              string
	Count            int
	TimeSeconds      int
	EstimatedSeconds int
	UntaggedImports  int
}

// TypeAggregation represents aggregated stats for a source type
type TypeAggregation struct {
	Type        string
	Count       int
	TimeSeconds int
}

// AggregateByTag returns entry counts and time aggregated by tag for entries
// with activity in [start, end), longest time first. Each entry contributes to exactly
// one row, including the empty Tag row for untagged entries, so summing
// the rows gives the report totals.
func (r *EntryRepository) AggregateByTag(ctx context.Context, start, end time.Time) ([]TagAggregation, error) {
	query := `
		SELECT COALESCE(tag, ''), COUNT(*), SUM(` + trackedSecondsSQL + `),
		       COALESCE(SUM(` + trackedSecondsSQL + `) FILTER (WHERE COALESCE(time_spent_seconds,0) <= 0), 0),
		       COUNT(*) FILTER (WHERE ` + untaggedImportSQL + `)
		FROM entries
		WHERE ` + activityTimeSQL + ` >= $1 AND ` + activityTimeSQL + ` < $2
		GROUP BY 1
		ORDER BY 3 DESC, 2 DESC, 1
	`

	rows, err := r.pool.Query(ctx, query, start, end)
	if err != nil {
		return nil, fmt.Errorf("failed to aggregate by tag: %w", err)
	}
	results, err := pgx.CollectRows(rows, pgx.RowToStructByPos[TagAggregation])
	if err != nil {
		return nil, fmt.Errorf("failed to aggregate by tag: %w", err)
	}
	return results, nil
}

// AggregateByType returns entry counts and time aggregated by source type for
// entries with activity in [start, end)
func (r *EntryRepository) AggregateByType(ctx context.Context, start, end time.Time) ([]TypeAggregation, error) {
	query := `
		SELECT COALESCE(BTRIM(source_type), ''), COUNT(*), SUM(` + trackedSecondsSQL + `)
		FROM entries
		WHERE ` + activityTimeSQL + ` >= $1 AND ` + activityTimeSQL + ` < $2
		GROUP BY 1
		ORDER BY 2 DESC, 1
	`

	rows, err := r.pool.Query(ctx, query, start, end)
	if err != nil {
		return nil, fmt.Errorf("failed to aggregate by type: %w", err)
	}
	results, err := pgx.CollectRows(rows, pgx.RowToStructByPos[TypeAggregation])
	if err != nil {
		return nil, fmt.Errorf("failed to aggregate by type: %w", err)
	}
	return results, nil
}

// WeekAggregation represents aggregated stats for one calendar week
type WeekAggregation struct {
	WeekStart   time.Time // the week's Monday, as a UTC midnight
	Count       int
	TimeSeconds int
}

// AggregateByWeek returns entry counts and time per Monday-start week, in
// the IANA zone tz, for entries with activity in [start, end). Weeks without
// entries are omitted.
func (r *EntryRepository) AggregateByWeek(ctx context.Context, start, end time.Time, tz string) ([]WeekAggregation, error) {
	query := `
		SELECT date_trunc('week', ` + activityTimeSQL + ` AT TIME ZONE $3)::date AS week, COUNT(*),
		       SUM(` + trackedSecondsSQL + `)
		FROM entries
		WHERE ` + activityTimeSQL + ` >= $1 AND ` + activityTimeSQL + ` < $2
		GROUP BY week
		ORDER BY week
	`

	rows, err := r.pool.Query(ctx, query, start, end, tz)
	if err != nil {
		return nil, fmt.Errorf("failed to aggregate by week: %w", err)
	}
	results, err := pgx.CollectRows(rows, pgx.RowToStructByPos[WeekAggregation])
	if err != nil {
		return nil, fmt.Errorf("failed to aggregate by week: %w", err)
	}
	return results, nil
}

// CountActiveDays returns how many calendar days, in the IANA zone tz, have
// at least one entry with activity in [start, end)
func (r *EntryRepository) CountActiveDays(ctx context.Context, start, end time.Time, tz string) (int, error) {
	query := `
		SELECT COUNT(DISTINCT (` + activityTimeSQL + ` AT TIME ZONE $3)::date)
		FROM entries
		WHERE ` + activityTimeSQL + ` >= $1 AND ` + activityTimeSQL + ` < $2
	`

	var days int
	if err := r.pool.QueryRow(ctx, query, start, end, tz).Scan(&days); err != nil {
		return 0, fmt.Errorf("failed to count active days: %w", err)
	}

	return days, nil
}
