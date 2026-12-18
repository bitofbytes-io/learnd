package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/drywaters/learnd/internal/takeout"
	"github.com/drywaters/learnd/internal/urlutil"
	"github.com/jackc/pgx/v5"
)

// TakeoutResult contains disjoint counts for the archive's mappable rows.
type TakeoutResult struct {
	New        int // would be added in preview; actually added in apply
	Duplicates int // archive repeats and existing exact matches
}

type watchEventKey struct {
	url     string
	instant time.Time
}

// pgx encodes timestamptz at microsecond precision. Use the same instant
// for the query, in-memory matching, and insertion, even when an archive
// supplies fractions more precise than PostgreSQL can store.
func storedWatchTime(instant time.Time) time.Time {
	return instant.UTC().Truncate(time.Microsecond)
}

// ImportYouTubeHistory previews or atomically imports exact video + instant
// events. Existing entries are not modified. A manual entry with an explicit
// matching watch time counts as a duplicate; a creation timestamp alone does not.
func (r *EntryRepository) ImportYouTubeHistory(ctx context.Context, events []takeout.Event, apply bool) (TakeoutResult, error) {
	if len(events) == 0 {
		return TakeoutResult{}, nil
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return TakeoutResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	keys := make(map[watchEventKey]bool, len(events))
	urls := make([]string, 0, len(events))
	times := make([]time.Time, 0, len(events))
	for _, event := range events {
		urls = append(urls, event.URL)
		times = append(times, storedWatchTime(event.OccurredAt))
	}
	// Use an indexed join for past imports, including entries whose visible
	// activity time was corrected; manual records may use short/alternate URLs.
	const query = `
		SELECT e.normalized_url, e.youtube_takeout_at
		FROM unnest($1::text[], $2::timestamptz[]) AS input(url, instant)
		JOIN entries e ON e.normalized_url = input.url AND e.youtube_takeout_at = input.instant
		WHERE e.youtube_takeout_at IS NOT NULL
		UNION ALL
		SELECT source_url, occurred_at FROM entries
		WHERE youtube_takeout_at IS NULL AND occurred_at IS NOT NULL
		  AND ` + activityTimeSQL + ` = ANY($2::timestamptz[])
	`
	rows, err := tx.Query(ctx, query, urls, times)
	if err != nil {
		return TakeoutResult{}, err
	}
	var source string
	var instant time.Time
	_, err = pgx.ForEachRow(rows, []any{&source, &instant}, func() error {
		if url, ok := urlutil.CanonicalYouTubeURL(source); ok {
			keys[watchEventKey{url, storedWatchTime(instant)}] = true
		}
		return nil
	})
	if err != nil {
		return TakeoutResult{}, fmt.Errorf("check existing watch history: %w", err)
	}

	urls, times = urls[:0], times[:0]
	titles := make([]string, 0, len(events))
	for _, event := range events {
		key := watchEventKey{event.URL, storedWatchTime(event.OccurredAt)}
		if keys[key] {
			continue
		}
		keys[key] = true
		urls = append(urls, key.url)
		times = append(times, key.instant)
		titles = append(titles, event.Title)
	}
	added := len(urls)
	if apply && added > 0 {
		const insert = `
			INSERT INTO entries (source_url, normalized_url, source_type, domain, title,
				occurred_at, youtube_takeout_at, enrichment_status, summary_status)
			SELECT url, url, 'youtube', 'www.youtube.com', NULLIF(title, ''),
				instant, instant, 'skipped', 'skipped'
			FROM unnest($1::text[], $2::timestamptz[], $3::text[]) AS input(url, instant, title)
			-- Stable lock ordering for concurrent imports of overlapping archives.
			ORDER BY url, instant
			ON CONFLICT (normalized_url, youtube_takeout_at)
				WHERE youtube_takeout_at IS NOT NULL DO NOTHING
		`
		tag, err := tx.Exec(ctx, insert, urls, times, titles)
		if err != nil {
			return TakeoutResult{}, fmt.Errorf("apply watch history: %w", err)
		}
		added = int(tag.RowsAffected())
	}
	if apply {
		if err := tx.Commit(ctx); err != nil {
			return TakeoutResult{}, fmt.Errorf("commit watch history: %w", err)
		}
	}
	return TakeoutResult{New: added, Duplicates: len(events) - added}, nil
}
