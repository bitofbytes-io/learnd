package repository

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/drywaters/learnd/internal/model"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const JobLease = 5 * time.Minute

// ErrClaimLost means a refreshed or reclaimed job must discard its old result.
var ErrClaimLost = errors.New("job claim is no longer current")

type JobKind string

const (
	EnrichmentJob JobKind = "enrichment"
	SummaryJob    JobKind = "summary"
)

type JobClaim struct {
	Entry        model.Entry
	Token        uuid.UUID
	ForceRefresh bool
	Backfill     bool
}

// ClaimJob locks and claims one eligible entry in a single statement. No connection
// remains checked out after the returned snapshot has been scanned.
func (r *EntryRepository) ClaimJob(ctx context.Context, kind JobKind) (*JobClaim, error) {
	return claimJob(ctx, r.pool, kind, false)
}

type jobQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func claimJob(ctx context.Context, db jobQuerier, kind JobKind, backfill bool) (*JobClaim, error) {
	if kind != EnrichmentJob && kind != SummaryJob {
		return nil, fmt.Errorf("invalid job kind %q", kind)
	}
	prerequisite := ""
	if kind == SummaryJob {
		prerequisite = "AND enrichment_status = 'ok'"
	}
	pending, processing := model.StatusPending, model.StatusProcessing
	if backfill {
		pending, processing = model.StatusBackfillPending, model.StatusBackfillProcessing
	}
	// Use the fixed status literals so PostgreSQL can use each queue's partial indexes.
	query := fmt.Sprintf(`
 WITH candidate AS (
   SELECT id FROM entries
   WHERE (%[1]s_status = '%[3]s' OR (%[1]s_status = '%[4]s'
     AND (%[1]s_lease_expires_at IS NULL OR %[1]s_lease_expires_at <= NOW()))) %[2]s
   ORDER BY created_at, id LIMIT 1 FOR UPDATE SKIP LOCKED
 )
 UPDATE entries e SET %[1]s_status = '%[4]s', %[1]s_error = NULL,
   %[1]s_claim_token = $1, %[1]s_lease_expires_at = NOW() + $2 * INTERVAL '1 second'
 FROM candidate c WHERE e.id = c.id
 RETURNING e.id, e.source_url, e.canonical_url, e.title, e.description, e.source_type, e.tag, e.summary_force_refresh`, kind, prerequisite, pending, processing)
	claim := &JobClaim{Token: uuid.New(), Backfill: backfill}
	err := db.QueryRow(ctx, query, claim.Token, JobLease.Seconds()).Scan(
		&claim.Entry.ID, &claim.Entry.SourceURL, &claim.Entry.CanonicalURL, &claim.Entry.Title,
		&claim.Entry.Description, &claim.Entry.SourceType, &claim.Entry.Tag, &claim.ForceRefresh)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claim %s: %w", kind, err)
	}
	return claim, nil
}

// FinishJob records failure, skip, or cancellation only for the current lease.
func (r *EntryRepository) FinishJob(ctx context.Context, kind JobKind, claim *JobClaim, status model.ProcessingStatus, message *string) error {
	if kind != EnrichmentJob && kind != SummaryJob {
		return fmt.Errorf("invalid job kind %q", kind)
	}
	if status != model.StatusPending && status != model.StatusFailed && status != model.StatusSkipped {
		return fmt.Errorf("invalid terminal status %q", status)
	}
	if claim.Backfill && status == model.StatusPending {
		status = model.StatusBackfillPending
	}
	extra := ""
	if kind == EnrichmentJob {
		// A failed fetch blocks its dependent summary. A manual retry of the
		// fetch can still unblock the pending summary.
		extra = `, enriched_at = CASE WHEN $3 = 'failed' THEN NOW() ELSE enriched_at END,
        summary_status = CASE WHEN $3 IN ('failed','skipped') AND summary_status = 'backfill_pending'
            THEN 'pending' ELSE summary_status END`
	}
	query := fmt.Sprintf(`UPDATE entries SET %[1]s_status = $3, %[1]s_error = $4,
 %[1]s_claim_token = NULL, %[1]s_lease_expires_at = NULL %[2]s
 WHERE id = $1 AND %[1]s_status IN ('processing', 'backfill_processing') AND %[1]s_claim_token = $2 AND %[1]s_lease_expires_at > clock_timestamp()`, kind, extra)
	result, err := r.pool.Exec(ctx, query, claim.Entry.ID, claim.Token, status, message)
	if err != nil {
		return fmt.Errorf("finish %s: %w", kind, err)
	}
	if result.RowsAffected() == 0 {
		return ErrClaimLost
	}
	return nil
}

// CompleteEnrichment saves an enrichment result for the current lease. Title,
// description, and source type are user-editable, so each is written only if
// it still equals the value captured at claim time (no edit since the claim)
// and that value was empty (or the default source type). Any edit made while
// the job ran, including clearing a field or choosing "other", is kept, as is a
// value already on the entry when it was claimed. The row lock makes this check
// see any edit that committed before the save.
func (r *EntryRepository) CompleteEnrichment(ctx context.Context, claim *JobClaim, result *EnrichmentResult) error {
	command, err := r.pool.Exec(ctx, `UPDATE entries
 SET canonical_url = $3, domain = $4,
 source_type = CASE WHEN source_type = $11::text AND $11::text = 'other' THEN $5 ELSE source_type END,
 title = CASE WHEN title IS NOT DISTINCT FROM $12::text AND COALESCE($12::text, '') = '' THEN $6 ELSE title END,
 description = CASE WHEN description IS NOT DISTINCT FROM $13::text AND btrim(COALESCE($13::text, ''), E' \t\r\n') = '' THEN $7 ELSE description END,
 published_at = $8, runtime_seconds = $9, metadata_json = $10,
 enrichment_status = 'ok', enrichment_error = NULL, enriched_at = NOW(),
 enrichment_claim_token = NULL, enrichment_lease_expires_at = NULL
 WHERE id = $1 AND enrichment_status IN ('processing', 'backfill_processing') AND enrichment_claim_token = $2
 AND enrichment_lease_expires_at > clock_timestamp()`, claim.Entry.ID, claim.Token,
		result.CanonicalURL, result.Domain, result.SourceType, result.Title, result.Description,
		result.PublishedAt, result.RuntimeSeconds, result.MetadataJSON,
		claim.Entry.SourceType, claim.Entry.Title, claim.Entry.Description)
	if err != nil {
		return fmt.Errorf("complete enrichment: %w", err)
	}
	if command.RowsAffected() == 0 {
		return ErrClaimLost
	}
	return nil
}

const storeSummaryCacheSQL = `
		INSERT INTO summary_cache (url_hash, canonical_url, summary_text, provider, model, version)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (url_hash) DO UPDATE SET
			summary_text = EXCLUDED.summary_text,
			provider = EXCLUDED.provider,
			model = EXCLUDED.model,
			version = EXCLUDED.version,
			created_at = NOW()
	`

// CompleteSummary commits the entry and optional cache atomically. Lock ordering
// matches ResetSummary: entry first, cache second. Losing ownership writes neither.
func (r *EntryRepository) CompleteSummary(ctx context.Context, claim *JobClaim, result *model.Summary, cacheResult bool) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	command, err := tx.Exec(ctx, `UPDATE entries SET summary_text = $3, summary_provider = $4,
 summary_model = $5, summary_version = $6, summary_generated_at = $7,
 summary_status = 'ok', summary_error = NULL, summary_force_refresh = FALSE,
 summary_claim_token = NULL, summary_lease_expires_at = NULL
 WHERE id = $1 AND summary_status IN ('processing', 'backfill_processing') AND summary_claim_token = $2
 AND summary_lease_expires_at > clock_timestamp()`, claim.Entry.ID, claim.Token,
		result.Text, result.Provider, result.Model, result.Version, result.GeneratedAt)
	if err != nil {
		return fmt.Errorf("complete summary: %w", err)
	}
	if command.RowsAffected() == 0 {
		return ErrClaimLost
	}
	if cacheResult {
		url := claim.summaryURL()
		_, err = tx.Exec(ctx, storeSummaryCacheSQL, SummaryURLHash(url), url, result.Text, result.Provider, result.Model, result.Version)
		if err != nil {
			return fmt.Errorf("cache summary: %w", err)
		}
	}
	return tx.Commit(ctx)
}

// MaxBulkRetry caps how many entries RetryFailedJobs requeues per kind in one
// call, so a large backlog reaches the providers over several clicks instead of
// all at once.
const MaxBulkRetry = 50

// FailedJobs counts the jobs requeued by RetryFailedJobs.
type FailedJobs struct {
	Enrichment int
	Summary    int
}

// RetryFailedJobs requeues up to MaxBulkRetry failed enrichments, oldest first,
// and, when includeSummaries is set, as many failed summaries. It matches
// failed rows only, so processing rows and their leases are never touched, and
// a second call finds nothing already requeued. Rows locked by a concurrent
// writer are skipped. Like ResetSummary, a requeued summary sets
// summary_force_refresh so the worker bypasses the cache; the displayed summary
// text is kept until a fresh one replaces it. It returns how many of each were
// requeued.
func (r *EntryRepository) RetryFailedJobs(ctx context.Context, includeSummaries bool) (FailedJobs, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return FailedJobs{}, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var requeued FailedJobs
	// $1 is the per-kind limit; each statement locks and updates the same rows.
	const requeue = `UPDATE entries SET %[1]s_status = 'pending', %[1]s_error = NULL,
 %[1]s_claim_token = NULL, %[1]s_lease_expires_at = NULL%[2]s
 WHERE id IN (SELECT id FROM entries WHERE %[1]s_status = 'failed'
 ORDER BY created_at, id LIMIT $1 FOR UPDATE SKIP LOCKED)`
	command, err := tx.Exec(ctx, fmt.Sprintf(requeue, EnrichmentJob, ", enriched_at = NULL"), MaxBulkRetry)
	if err != nil {
		return FailedJobs{}, fmt.Errorf("requeue failed enrichments: %w", err)
	}
	requeued.Enrichment = int(command.RowsAffected())
	if includeSummaries {
		command, err = tx.Exec(ctx, fmt.Sprintf(requeue, SummaryJob, ", summary_force_refresh = TRUE"), MaxBulkRetry)
		if err != nil {
			return FailedJobs{}, fmt.Errorf("requeue failed summaries: %w", err)
		}
		requeued.Summary = int(command.RowsAffected())
	}
	if err := tx.Commit(ctx); err != nil {
		return FailedJobs{}, err
	}
	return requeued, nil
}

func SummaryURLHash(canonicalURL string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(canonicalURL)))
}

var (
	ErrEntryNotFound          = errors.New("entry not found")
	ErrSummaryContentRequired = errors.New("save a title or description before requesting a summary")
	ErrEnrichmentRequired     = errors.New("fetch metadata before requesting a summary")
)

// ResetSummary preserves the displayed summary while revoking current work and
// forcing the next attempt to obtain fresh content from the configured provider.
func (r *EntryRepository) ResetSummary(ctx context.Context, id uuid.UUID) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var canonicalURL string
	var ready bool
	var content model.Entry
	// Lock first so a concurrent re-fetch cannot change eligibility between
	// the check and the reset. Never invalidate a cache for an ineligible row.
	err = tx.QueryRow(ctx, `SELECT COALESCE(NULLIF(canonical_url, ''), source_url), enrichment_status = 'ok', title, description
 FROM entries WHERE id = $1 FOR UPDATE`, id).Scan(&canonicalURL, &ready, &content.Title, &content.Description)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrEntryNotFound
	}
	if err != nil {
		return fmt.Errorf("check summary eligibility: %w", err)
	}
	if !ready {
		return ErrEnrichmentRequired
	}
	if !content.HasSummaryContent() {
		return ErrSummaryContentRequired
	}
	if _, err = tx.Exec(ctx, `UPDATE entries SET summary_status = 'pending', summary_error = NULL,
 summary_force_refresh = TRUE, summary_claim_token = NULL, summary_lease_expires_at = NULL
 WHERE id = $1`, id); err != nil {
		return fmt.Errorf("reset summary: %w", err)
	}
	if _, err = tx.Exec(ctx, `DELETE FROM summary_cache WHERE url_hash = $1`, SummaryURLHash(canonicalURL)); err != nil {
		return fmt.Errorf("invalidate summary cache: %w", err)
	}
	return tx.Commit(ctx)
}
