package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/drywaters/learnd/internal/enricher"
	"github.com/drywaters/learnd/internal/metrics"
	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/repository"
	"github.com/drywaters/learnd/internal/summarizer"
)

// Worker processes entries in the background
type Worker struct {
	entryRepo      *repository.EntryRepository
	enrichRegistry *enricher.Registry
	summarizer     summarizer.Summarizer

	interval          time.Duration
	batchSize         int
	processingTimeout time.Duration
	backfill          model.YouTubeBackfill

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// Config holds worker configuration
type Config struct {
	Interval  time.Duration
	BatchSize int
	Backfill  model.YouTubeBackfill
}

// New creates a new background worker
func New(
	entryRepo *repository.EntryRepository,
	enrichRegistry *enricher.Registry,
	sum summarizer.Summarizer,
	cfg Config,
) *Worker {
	if cfg.Interval == 0 {
		cfg.Interval = 10 * time.Second
	}
	if cfg.BatchSize == 0 {
		cfg.BatchSize = 5
	}

	cfg.Backfill.Gemini = cfg.Backfill.Gemini && sum != nil
	cfg.Backfill.YouTube = cfg.Backfill.YouTube && enrichRegistry != nil

	return &Worker{
		entryRepo:         entryRepo,
		enrichRegistry:    enrichRegistry,
		summarizer:        sum,
		interval:          cfg.Interval,
		batchSize:         cfg.BatchSize,
		processingTimeout: jobTimeout,
		backfill:          cfg.Backfill,
	}
}

// Start begins the background processing loops
func (w *Worker) Start(ctx context.Context) {
	slog.Info("starting background worker", "interval", w.interval, "batch_size", w.batchSize)

	ctx, w.cancel = context.WithCancel(ctx)
	w.startLoop(ctx, func() { w.process(ctx, repository.EnrichmentJob) })
	if w.summarizer != nil {
		w.startLoop(ctx, func() { w.process(ctx, repository.SummaryJob) })
	}
	if w.backfill.YouTube || w.backfill.Gemini {
		w.startLoop(ctx, func() { w.processBackfill(ctx) })
	}
}

// Stop gracefully stops the worker
func (w *Worker) Stop() {
	slog.Info("stopping background worker")
	if w.cancel != nil {
		w.cancel()
	}
	w.wg.Wait()
	slog.Info("background worker stopped")
}

func (w *Worker) startLoop(ctx context.Context, tick func()) {
	w.wg.Go(func() {
		ticker := time.NewTicker(w.interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				tick()
			}
		}
	})
}

// Backfill never consumes the normal batch allowance.
func (w *Worker) processBackfill(ctx context.Context) {
	kind, claim, err := w.entryRepo.ClaimYouTubeBackfill(ctx, w.backfill)
	if err != nil {
		slog.Error("claim YouTube backfill", "error", err)
		return
	}
	if claim == nil {
		return
	}
	if kind == repository.EnrichmentJob {
		w.enrich(ctx, claim)
	} else {
		w.summarize(ctx, claim)
	}
}

const jobTimeout = 2 * time.Minute

// process claims and runs up to batchSize jobs of one kind. Summary jobs wait
// while no summarizer is configured.
func (w *Worker) process(ctx context.Context, kind repository.JobKind) {
	run := w.enrich
	if kind == repository.SummaryJob {
		if w.summarizer == nil {
			return
		}
		run = w.summarize
	}
	for i := 0; i < w.batchSize && ctx.Err() == nil; i++ {
		claim, err := w.entryRepo.ClaimJob(ctx, kind)
		if err != nil {
			slog.Error("claim job", "kind", kind, "error", err)
			return
		}
		if claim == nil {
			return
		}
		run(ctx, claim)
	}
}

func (w *Worker) enrich(parent context.Context, claim *repository.JobClaim) {
	ctx, cancel := context.WithTimeout(parent, w.processingTimeout)
	defer cancel()
	result, err := w.enrichRegistry.Enrich(ctx, claim.Entry.SourceURL)
	cancel()
	if err != nil {
		w.finishError(parent, repository.EnrichmentJob, claim, err)
		return
	}
	var metadata []byte
	if len(result.Metadata) > 0 {
		metadata, err = json.Marshal(result.Metadata)
		if err != nil {
			slog.Warn("marshal enrichment metadata", "id", claim.Entry.ID, "error", err)
			metadata = nil
		}
	}
	saveCtx, cancelSave := context.WithTimeout(parent, 5*time.Second)
	defer cancelSave()
	err = w.entryRepo.CompleteEnrichment(saveCtx, claim, &repository.EnrichmentResult{
		CanonicalURL: result.CanonicalURL, Domain: result.Domain, SourceType: result.SourceType,
		Title: sanitizeUTF8(result.Title), Description: sanitizeUTF8(result.Description),
		PublishedAt: result.PublishedAt, RuntimeSeconds: result.RuntimeSeconds, MetadataJSON: metadata,
	})
	w.saved(parent, repository.EnrichmentJob, claim, metrics.ResultSuccess, err)
}

func (w *Worker) summarize(parent context.Context, claim *repository.JobClaim) {
	ctx, cancel := context.WithTimeout(parent, w.processingTimeout)
	defer cancel()
	entry := claim.Entry
	if !entry.HasSummaryContent() {
		err := w.entryRepo.FinishJob(ctx, repository.SummaryJob, claim, model.StatusSkipped, nil)
		w.saved(parent, repository.SummaryJob, claim, metrics.ResultSkipped, err)
		return
	}
	var result *model.Summary
	var err error
	if !claim.ForceRefresh {
		result, err = w.entryRepo.CachedSummary(ctx, claim)
		if err != nil {
			w.saved(parent, repository.SummaryJob, claim, metrics.ResultSuccess, err)
			return
		}
	}
	generate := result == nil
	if generate {
		input := summarizer.Input{SourceType: entry.SourceType}
		if entry.Title != nil {
			input.Title = *entry.Title
		}
		if entry.Description != nil {
			input.Description = *entry.Description
		}
		if entry.Tag != nil {
			input.Tag = *entry.Tag
		}
		result, err = w.summarizer.Summarize(ctx, input)
		if err != nil {
			w.finishError(parent, repository.SummaryJob, claim, err)
			return
		}
	}
	cancel()
	saveCtx, cancelSave := context.WithTimeout(parent, 5*time.Second)
	defer cancelSave()
	err = w.entryRepo.CompleteSummary(saveCtx, claim, result, generate)
	w.saved(parent, repository.SummaryJob, claim, metrics.ResultSuccess, err)
}

// Provider failures require manual retry. Shutdown and quota pauses preserve
// pending work. Cleanup is bounded, with lease expiry as a fallback.
func (w *Worker) finishError(parent context.Context, kind repository.JobKind, claim *repository.JobClaim, cause error) {
	status := model.StatusFailed
	message := jobErrorMessage(cause)
	errorMessage := &message
	if parent.Err() != nil {
		status = model.StatusPending
		errorMessage = nil
	}
	if claim.Backfill && (errors.Is(cause, enricher.ErrYouTubeLimited) || summarizer.GeminiLimited(cause)) {
		// A transient database outage must not lose the provider denial.
		// Retry the idempotent pause, never the provider call. Only this
		// backfill loop waits. Shutdown still gets one bounded attempt.
		timeout, stop := context.WithTimeout(parent, repository.JobLease)
		defer stop()
		for {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := w.entryRepo.HoldLimitedBackfill(cleanup, kind, claim)
			cancel()
			if err == nil {
				return
			}
			slog.Error("pause YouTube backfill", "error", err)
			select {
			case <-timeout.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}
	cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := w.entryRepo.FinishJob(cleanup, kind, claim, status, errorMessage)
	if err != nil && !errors.Is(err, repository.ErrClaimLost) {
		slog.Error("finish job", "kind", kind, "id", claim.Entry.ID, "error", err)
	}
	// Count a failure only once it is recorded; an unsaved one is retried later.
	if err == nil && status == model.StatusFailed {
		metrics.Job(string(kind), metrics.ResultFailure)
	}
}

// saved records the outcome of a job's final write. result is the
// learnd_jobs_total result for a successful write. A failed write is not
// counted: the claim stays leased and the job runs again after the lease
// expires.
func (w *Worker) saved(parent context.Context, kind repository.JobKind, claim *repository.JobClaim, result string, err error) {
	if err == nil {
		slog.Info("completed job", "kind", kind, "id", claim.Entry.ID)
		metrics.Job(string(kind), result)
		return
	}
	if errors.Is(err, repository.ErrClaimLost) {
		return
	}
	slog.Error("save job", "kind", kind, "id", claim.Entry.ID, "error", err)
	// Database failures leave the claim leased for recovery. Cancellation makes a
	// best-effort immediate release, avoiding waits during a normal shutdown.
	if parent.Err() != nil {
		w.finishError(parent, kind, claim, err)
	}
}

// jobErrorMessage returns error text that is safe to persist and display.
// A *url.Error embeds the full request URL, which may carry credentials in its
// query string or userinfo, so that URL is reduced to scheme, host, and path.
func jobErrorMessage(cause error) string {
	message := cause.Error()
	var urlErr *url.Error
	if errors.As(cause, &urlErr) && urlErr.URL != "" {
		redacted := redactURL(urlErr.URL)
		message = strings.ReplaceAll(message, fmt.Sprintf("%q", urlErr.URL), fmt.Sprintf("%q", redacted))
		message = strings.ReplaceAll(message, urlErr.URL, redacted)
	}
	return message
}

func redactURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "[redacted URL]"
	}
	return (&url.URL{Scheme: parsed.Scheme, Host: parsed.Host, Path: parsed.Path}).String()
}

// sanitizeUTF8 removes invalid UTF-8 byte sequences from a string.
// This prevents PostgreSQL errors when storing text that may contain
// malformed characters from web scraping.
func sanitizeUTF8(s string) string {
	return strings.ToValidUTF8(s, "")
}
