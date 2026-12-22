package repository

import (
	"context"
	"fmt"

	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/urlutil"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const backfillWork = `enrichment_status IN ('backfill_pending','backfill_processing')
    OR summary_status IN ('backfill_pending','backfill_processing')`

type backfillCandidates struct {
	ids                []uuid.UUID
	fetch, summarize   []bool
	fetches, summaries int
}

// Preview and start use the same eligibility rules. Validate direct video links
// with the provider's parser, since users can assign the YouTube type to any URL.
// On start, lock before deciding which fields are empty so edits cannot race us.
func backfillTargets(ctx context.Context, tx pgx.Tx, opts model.YouTubeBackfill, lock bool) (backfillCandidates, error) {
	var targets backfillCandidates
	query := `SELECT id, source_url, enrichment_status,
        btrim(COALESCE(description, ''), E' \t\r\n') = '',
        btrim(COALESCE(summary_text, ''), E' \t\r\n') = '',
        btrim(COALESCE(title, ''), E' \t\r\n') <> ''
        FROM entries
        WHERE source_type = 'youtube'
          AND enrichment_status IN ('ok','skipped','failed')
          AND summary_status IN ('ok','skipped','failed','pending')
          -- With Gemini disabled, a pending summary cannot run. Leave it
          -- pending while allowing a missing description to be fetched.
          AND (NOT $1::boolean OR summary_status <> 'pending' OR enrichment_status <> 'ok')
          AND (btrim(COALESCE(description, ''), E' \t\r\n') = ''
               OR btrim(COALESCE(summary_text, ''), E' \t\r\n') = '')
          AND NOT summary_force_refresh`
	if lock {
		query += " ORDER BY id FOR UPDATE"
	}
	rows, err := tx.Query(ctx, query, opts.Gemini)
	if err != nil {
		return targets, err
	}
	var id uuid.UUID
	var source, enrichment string
	var missingDescription, missingSummary, hasTitle bool
	_, err = pgx.ForEachRow(rows, []any{&id, &source, &enrichment, &missingDescription, &missingSummary, &hasTitle}, func() error {
		if urlutil.YouTubeVideoID(source) == "" {
			return nil
		}
		wantSummary := opts.Gemini && missingSummary
		fetch := opts.YouTube && (missingDescription || (wantSummary && enrichment != "ok"))
		summarize := wantSummary && (fetch || enrichment == "ok" && (hasTitle || !missingDescription))
		if fetch {
			targets.fetches++
		}
		if summarize {
			targets.summaries++
		}
		if lock && (fetch || summarize) {
			targets.ids = append(targets.ids, id)
			targets.fetch = append(targets.fetch, fetch)
			targets.summarize = append(targets.summarize, summarize)
		}
		return nil
	})
	return targets, err
}

func (r *EntryRepository) YouTubeBackfillStatus(ctx context.Context, opts model.YouTubeBackfill) (model.YouTubeBackfillStatus, error) {
	var s model.YouTubeBackfillStatus
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return s, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	err = tx.QueryRow(ctx, `SELECT revision::text, total, paused, limited, remaining, waiting
        FROM youtube_backfill CROSS JOIN (
            SELECT count(*) AS remaining, count(*) FILTER (WHERE
                ($1 AND enrichment_status IN ('backfill_pending','backfill_processing')) OR
                ($2 AND enrichment_status = 'ok' AND summary_status IN ('backfill_pending','backfill_processing'))
            ) = 0 AS waiting
            FROM entries WHERE `+backfillWork+`
        ) work`, opts.YouTube, opts.Gemini).Scan(&s.Revision, &s.Total, &s.Paused, &s.Limited, &s.Remaining, &s.Waiting)
	s.Waiting = s.Waiting && s.Remaining > 0
	if err != nil || s.Remaining > 0 || (!opts.YouTube && !opts.Gemini) {
		return s, err
	}
	targets, err := backfillTargets(ctx, tx, opts, false)
	s.Fetches, s.Summaries = targets.fetches, targets.summaries
	return s, err
}

// StartYouTubeBackfill takes a snapshot. Repeated clicks during a run cannot
// refill it, unpause it, or include a subsequent private Takeout import.
func (r *EntryRepository) StartYouTubeBackfill(ctx context.Context, opts model.YouTubeBackfill) error {
	if !opts.YouTube && !opts.Gemini {
		return nil
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, "SELECT 1 FROM youtube_backfill FOR UPDATE"); err != nil {
		return err
	}
	var busy bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM entries WHERE `+backfillWork+`)`).Scan(&busy); err != nil || busy {
		return err
	}
	targets, err := backfillTargets(ctx, tx, opts, true)
	if err != nil || len(targets.ids) == 0 {
		return err
	}
	// Update each entry once, even if it needs both stages.
	tag, err := tx.Exec(ctx, `UPDATE entries e SET
        enrichment_status = CASE WHEN w.do_fetch THEN 'backfill_pending' ELSE enrichment_status END,
        enrichment_error = CASE WHEN w.do_fetch THEN NULL ELSE enrichment_error END,
        summary_status = CASE WHEN w.summarize THEN 'backfill_pending' ELSE summary_status END,
        summary_error = CASE WHEN w.summarize THEN NULL ELSE summary_error END
    FROM unnest($1::uuid[], $2::bool[], $3::bool[]) AS w(id, do_fetch, summarize)
    WHERE e.id = w.id`, targets.ids, targets.fetch, targets.summarize)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE youtube_backfill SET total = $1, paused = FALSE, limited = FALSE,
        revision = gen_random_uuid(), last_claim_token = NULL`, tag.RowsAffected()); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Ignore stale controls, especially a Resume from a tab showing a previous pause.
func (r *EntryRepository) PauseYouTubeBackfill(ctx context.Context, paused bool, revision string) error {
	_, err := r.pool.Exec(ctx, `UPDATE youtube_backfill SET paused = $1, limited = FALSE,
        revision = gen_random_uuid() WHERE revision::text = $2 AND paused <> $1`, paused, revision)
	return err
}

// HoldLimitedBackfill returns the affected job to the queue and pauses the run
// atomically. Even if an edit revoked the entry lease, a denial still applies
// to this run until a newer claim or run supersedes it.
func (r *EntryRepository) HoldLimitedBackfill(ctx context.Context, kind JobKind, claim *JobClaim) error {
	if kind != EnrichmentJob && kind != SummaryJob {
		return fmt.Errorf("invalid job kind %q", kind)
	}
	query := fmt.Sprintf(`WITH released AS (
        UPDATE entries SET %[1]s_status = 'backfill_pending', %[1]s_claim_token = NULL, %[1]s_lease_expires_at = NULL
        WHERE id = $1 AND %[1]s_status = 'backfill_processing'
          AND %[1]s_claim_token = $2 AND %[1]s_lease_expires_at > clock_timestamp()
    )
    UPDATE youtube_backfill SET paused = TRUE, limited = TRUE, revision = gen_random_uuid(),
        last_claim_token = NULL WHERE last_claim_token = $2`, kind)
	_, err := r.pool.Exec(ctx, query, claim.Entry.ID, claim.Token)
	return err
}

// ClaimYouTubeBackfill reserves a single slot across all replicas and both
// stages. The transaction ends before any provider call. Expired leases use
// the same gate as fresh work, including after an application restart.
func (r *EntryRepository) ClaimYouTubeBackfill(ctx context.Context, opts model.YouTubeBackfill) (JobKind, *JobClaim, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	gate, err := tx.Exec(ctx, `SELECT 1 FROM youtube_backfill
        WHERE NOT paused AND next_at <= NOW() AND total > 0
        AND NOT EXISTS (SELECT FROM entries WHERE
            (enrichment_status = 'backfill_processing' AND enrichment_lease_expires_at > NOW())
            OR (summary_status = 'backfill_processing' AND summary_lease_expires_at > NOW()))
        FOR UPDATE SKIP LOCKED`)
	if err != nil || gate.RowsAffected() == 0 {
		return "", nil, err
	}
	// Finish a ready summary first so the first results appear early.
	for _, kind := range []JobKind{SummaryJob, EnrichmentJob} {
		if kind == SummaryJob && !opts.Gemini || kind == EnrichmentJob && !opts.YouTube {
			continue
		}
		claim, err := claimJob(ctx, tx, kind, true)
		if err != nil {
			return "", nil, err
		}
		if claim == nil {
			continue
		}
		_, err = tx.Exec(ctx, `UPDATE youtube_backfill SET last_claim_token = $2,
            next_at = clock_timestamp() + $1 * INTERVAL '1 second'`, opts.Delay().Seconds(), claim.Token)
		if err != nil {
			return "", nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return "", nil, err
		}
		return kind, claim, nil
	}
	return "", nil, nil
}
