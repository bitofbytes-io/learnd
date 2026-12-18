package worker

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/drywaters/learnd/internal/enricher"
	"github.com/drywaters/learnd/internal/metrics"
	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/repository"
	"github.com/drywaters/learnd/internal/summarizer"
	"github.com/drywaters/learnd/internal/testdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func seedSummaryCache(t *testing.T, pool *pgxpool.Pool, cache *model.SummaryCache) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `INSERT INTO summary_cache (url_hash, canonical_url, summary_text, provider, model, version)
 VALUES ($1, $2, $3, $4, $5, $6)`,
		cache.URLHash, cache.CanonicalURL, cache.SummaryText, cache.Provider, cache.Model, cache.Version)
	if err != nil {
		t.Fatal(err)
	}
}

type fakeSummarizer struct {
	call func(context.Context, summarizer.Input) (*summarizer.Result, error)
}

func (s fakeSummarizer) Summarize(ctx context.Context, input summarizer.Input) (*summarizer.Result, error) {
	return s.call(ctx, input)
}

type fakeEnricher struct {
	call func(context.Context, string) (*enricher.Result, error)
}

func (e fakeEnricher) Enrich(ctx context.Context, url string) (*enricher.Result, error) {
	return e.call(ctx, url)
}
func (fakeEnricher) CanHandle(string) bool { return true }

func createWorkerEntry(t *testing.T, pool *pgxpool.Pool, ready bool) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	status := "pending"
	if ready {
		status = "ok"
	}
	err := pool.QueryRow(context.Background(), `INSERT INTO entries (source_url, normalized_url, title, enrichment_status)
 VALUES ($1, $1, 'Test article', $2) RETURNING id`, "https://example.test/"+uuid.NewString(), status).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestConcurrentWorkersCallProviderOncePerEntry(t *testing.T) {
	pool := testdb.New(t)
	repo := repository.NewEntryRepository(pool)
	cache := repository.NewSummaryCacheRepository(pool)
	for range 12 {
		createWorkerEntry(t, pool, true)
	}
	var calls atomic.Int32
	provider := fakeSummarizer{call: func(ctx context.Context, input summarizer.Input) (*summarizer.Result, error) {
		calls.Add(1)
		// Assert claims did not retain a connection while the provider runs.
		if pool.Stat().AcquiredConns() == pool.Stat().MaxConns() {
			t.Error("pool exhausted during provider call")
		}
		return &summarizer.Result{Text: "fresh", Provider: "fake", Model: "fake", Version: "1", GeneratedAt: time.Now()}, nil
	}}
	var group sync.WaitGroup
	for range 3 {
		group.Go(func() { New(repo, cache, nil, provider, Config{}).process(context.Background(), repository.SummaryJob) })
	}
	group.Wait()
	if calls.Load() != 12 {
		t.Fatalf("provider calls = %d, want 12", calls.Load())
	}
	var completed int
	if err := pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM entries WHERE summary_status = 'ok'`).Scan(&completed); err != nil || completed != 12 {
		t.Fatalf("completed %d: %v", completed, err)
	}
}

func TestSummaryCacheHitSkipsProvider(t *testing.T) {
	pool := testdb.New(t)
	repo := repository.NewEntryRepository(pool)
	id := createWorkerEntry(t, pool, true)
	const canonical = "https://example.test/canonical"
	if _, err := pool.Exec(t.Context(), "UPDATE entries SET canonical_url = $1 WHERE id = $2", canonical, id); err != nil {
		t.Fatal(err)
	}
	seedSummaryCache(t, pool, &model.SummaryCache{
		URLHash: repository.SummaryURLHash(canonical), CanonicalURL: canonical,
		SummaryText: "from cache", Provider: "fake", Model: "cached-model", Version: "1",
	})
	provider := fakeSummarizer{call: func(context.Context, summarizer.Input) (*summarizer.Result, error) {
		t.Fatal("cache hit called the provider")
		return nil, nil
	}}
	New(repo, repository.NewSummaryCacheRepository(pool), nil, provider, Config{}).process(t.Context(), repository.SummaryJob)
	entry, err := repo.GetByID(t.Context(), id)
	if err != nil || entry == nil {
		t.Fatalf("load entry: %v", err)
	}
	if entry.SummaryStatus != model.StatusOK || entry.SummaryText == nil || *entry.SummaryText != "from cache" ||
		entry.SummaryModel == nil || *entry.SummaryModel != "cached-model" {
		t.Fatalf("cached summary was not saved: %+v", entry)
	}
}

func TestRefreshDuringProviderCallDiscardsOldResult(t *testing.T) {
	pool := testdb.New(t)
	repo := repository.NewEntryRepository(pool)
	cache := repository.NewSummaryCacheRepository(pool)
	id := createWorkerEntry(t, pool, true)
	started := make(chan struct{})
	release := make(chan struct{})
	provider := fakeSummarizer{call: func(ctx context.Context, input summarizer.Input) (*summarizer.Result, error) {
		close(started)
		<-release
		return &summarizer.Result{Text: "stale", Provider: "fake", Model: "fake", Version: "1", GeneratedAt: time.Now()}, nil
	}}
	oldWorker := New(repo, cache, nil, provider, Config{BatchSize: 1})
	done := make(chan struct{})
	go func() { defer close(done); oldWorker.process(context.Background(), repository.SummaryJob) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider never started")
	}
	if err := repo.ResetSummary(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-done
	entry, err := repo.GetByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if entry.SummaryText != nil || entry.SummaryStatus != model.StatusPending {
		t.Fatal("stale worker overwrote refresh")
	}
	// Even a cache inserted by another entry after reset cannot satisfy explicit refresh.
	oldCache := &model.SummaryCache{URLHash: repository.SummaryURLHash(entry.SourceURL), CanonicalURL: entry.SourceURL, SummaryText: "also stale", Provider: "fake", Model: "fake", Version: "1"}
	seedSummaryCache(t, pool, oldCache)
	var calls int
	fresh := fakeSummarizer{call: func(ctx context.Context, input summarizer.Input) (*summarizer.Result, error) {
		calls++
		return &summarizer.Result{Text: "fresh", Provider: "fake", Model: "fake", Version: "2", GeneratedAt: time.Now()}, nil
	}}
	New(repo, cache, nil, fresh, Config{BatchSize: 1}).process(context.Background(), repository.SummaryJob)
	entry, _ = repo.GetByID(context.Background(), id)
	if calls != 1 || entry.SummaryText == nil || *entry.SummaryText != "fresh" {
		t.Fatal("refresh did not bypass cache")
	}
}

func TestStopCancelsAndReleasesEnrichment(t *testing.T) {
	pool := testdb.New(t)
	repo := repository.NewEntryRepository(pool)
	id := createWorkerEntry(t, pool, false)
	started := make(chan struct{})
	fake := fakeEnricher{call: func(ctx context.Context, url string) (*enricher.Result, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 2*time.Minute {
			t.Error("missing processing deadline")
		}
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	worker := New(repo, repository.NewSummaryCacheRepository(pool), enricher.NewRegistry(fake), nil, Config{Interval: time.Millisecond})
	worker.Start(context.Background())
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		worker.Stop()
		t.Fatal("enricher never started")
	}
	done := make(chan struct{})
	go func() { worker.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not cancel external work")
	}
	entry, err := repo.GetByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if entry.EnrichmentStatus != model.StatusPending {
		t.Fatalf("status after stop: %s", entry.EnrichmentStatus)
	}
	if claim, err := repo.ClaimJob(context.Background(), repository.EnrichmentJob); err != nil || claim == nil {
		t.Fatalf("released job not claimable: %v", err)
	}
}

func TestProviderFailureRequiresRetryAndOptionalSummaryStaysPending(t *testing.T) {
	pool := testdb.New(t)
	repo := repository.NewEntryRepository(pool)
	cache := repository.NewSummaryCacheRepository(pool)
	id := createWorkerEntry(t, pool, true)
	New(repo, cache, nil, nil, Config{}).process(context.Background(), repository.SummaryJob)
	entry, _ := repo.GetByID(context.Background(), id)
	if entry.SummaryStatus != model.StatusPending {
		t.Fatal("missing optional provider changed job")
	}
	var calls int
	fake := fakeSummarizer{call: func(context.Context, summarizer.Input) (*summarizer.Result, error) {
		calls++
		return nil, errors.New("provider failure")
	}}
	worker := New(repo, cache, nil, fake, Config{})
	worker.process(context.Background(), repository.SummaryJob)
	worker.process(context.Background(), repository.SummaryJob)
	entry, _ = repo.GetByID(context.Background(), id)
	if calls != 1 || entry.SummaryStatus != model.StatusFailed {
		t.Fatalf("calls %d status %s", calls, entry.SummaryStatus)
	}
}

// jobCount reads learnd_jobs_total{job,result}, which is process-wide, so
// callers compare increases rather than totals.
func jobCount(t *testing.T, job, result string) float64 {
	t.Helper()
	families, err := metrics.NewRegistry().Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != "learnd_jobs_total" {
			continue
		}
		for _, m := range family.GetMetric() {
			labels := map[string]string{}
			for _, pair := range m.GetLabel() {
				labels[pair.GetName()] = pair.GetValue()
			}
			if labels["job"] == job && labels["result"] == result {
				return m.GetCounter().GetValue()
			}
		}
	}
	t.Fatalf("learnd_jobs_total{job=%q,result=%q} not exported", job, result)
	return 0
}

func TestJobOutcomesAreCounted(t *testing.T) {
	if string(repository.EnrichmentJob) != metrics.JobEnrichment || string(repository.SummaryJob) != metrics.JobSummary {
		t.Fatal("job kinds and metrics job labels differ")
	}
	pool := testdb.New(t)
	repo := repository.NewEntryRepository(pool)
	cache := repository.NewSummaryCacheRepository(pool)
	ctx := context.Background()

	series := [][2]string{
		{metrics.JobEnrichment, metrics.ResultSuccess},
		{metrics.JobSummary, metrics.ResultSuccess},
		{metrics.JobSummary, metrics.ResultFailure},
		{metrics.JobSummary, metrics.ResultSkipped},
	}
	before := map[[2]string]float64{}
	for _, s := range series {
		before[s] = jobCount(t, s[0], s[1])
	}

	// One summary succeeds, the next fails and the untitled entry is skipped.
	var calls int
	provider := fakeSummarizer{call: func(context.Context, summarizer.Input) (*summarizer.Result, error) {
		calls++
		if calls > 1 {
			return nil, errors.New("provider failure")
		}
		return &summarizer.Result{Text: "fresh", Provider: "fake", Model: "fake", Version: "1", GeneratedAt: time.Now()}, nil
	}}
	createWorkerEntry(t, pool, true)
	createWorkerEntry(t, pool, true)
	if _, err := pool.Exec(ctx, `INSERT INTO entries (source_url, normalized_url, enrichment_status)
 VALUES ('https://example.test/untitled', 'https://example.test/untitled', 'ok')`); err != nil {
		t.Fatal(err)
	}
	New(repo, cache, nil, provider, Config{}).process(ctx, repository.SummaryJob)

	// Enrich last, so the enriched entry is not also summarized above.
	createWorkerEntry(t, pool, false)
	registry := enricher.NewRegistry(fakeEnricher{call: func(context.Context, string) (*enricher.Result, error) {
		return &enricher.Result{SourceType: model.SourceTypeOther}, nil
	}})
	New(repo, cache, registry, nil, Config{}).process(ctx, repository.EnrichmentJob)

	for _, s := range series {
		if got := jobCount(t, s[0], s[1]) - before[s]; got != 1 {
			t.Errorf("learnd_jobs_total%v rose by %v, want 1", s, got)
		}
	}
}

func TestProcessingDeadlineDoesNotAutomaticallyRetry(t *testing.T) {
	for _, kind := range []repository.JobKind{repository.EnrichmentJob, repository.SummaryJob} {
		t.Run(string(kind), func(t *testing.T) {
			pool := testdb.New(t)
			repo := repository.NewEntryRepository(pool)
			id := createWorkerEntry(t, pool, kind == repository.SummaryJob)
			var calls int
			enrich := fakeEnricher{call: func(ctx context.Context, _ string) (*enricher.Result, error) {
				calls++
				<-ctx.Done()
				return nil, ctx.Err()
			}}
			summarize := fakeSummarizer{call: func(ctx context.Context, _ summarizer.Input) (*summarizer.Result, error) {
				calls++
				<-ctx.Done()
				return nil, ctx.Err()
			}}
			// Both providers match. The first one's timeout must end the attempt.
			backup := fakeEnricher{call: func(context.Context, string) (*enricher.Result, error) {
				t.Error("unexpected call to a later provider or fallback")
				return &enricher.Result{}, nil
			}}
			registry := enricher.NewRegistry(backup, enrich, backup)
			worker := New(repo, repository.NewSummaryCacheRepository(pool), registry, summarize, Config{})
			worker.processingTimeout = 50 * time.Millisecond
			process := func(ctx context.Context) { worker.process(ctx, kind) }
			// A live parent context distinguishes a job deadline from worker shutdown.
			parent := context.Background()
			process(parent)
			process(parent)
			if calls != 1 {
				t.Fatalf("timed-out provider called %d times; want one", calls)
			}
			entry, err := repo.GetByID(parent, id)
			if err != nil {
				t.Fatal(err)
			}
			status, message := entry.EnrichmentStatus, entry.EnrichmentError
			if kind == repository.SummaryJob {
				status, message = entry.SummaryStatus, entry.SummaryError
			}
			if status != model.StatusFailed || message == nil || *message != context.DeadlineExceeded.Error() {
				t.Fatalf("timeout status %s, error %v; want failed with deadline error", status, message)
			}
			claim, err := repo.ClaimJob(parent, kind)
			if err != nil || claim != nil {
				t.Fatalf("timed-out job was claimable: %v, %v", claim, err)
			}
		})
	}
}

func TestSuccessfulProviderResultHasSeparateSaveDeadline(t *testing.T) {
	for _, kind := range []repository.JobKind{repository.EnrichmentJob, repository.SummaryJob} {
		t.Run(string(kind), func(t *testing.T) {
			pool := testdb.New(t)
			repo := repository.NewEntryRepository(pool)
			id := createWorkerEntry(t, pool, kind == repository.SummaryJob)
			// Delay successful persistence beyond the provider's remaining time and count
			// committed saves. Claiming the job does not invoke this trigger.
			_, err := pool.Exec(context.Background(), `
    CREATE TABLE completed_job_saves (id UUID NOT NULL);
    CREATE FUNCTION delay_completed_job_save() RETURNS trigger LANGUAGE plpgsql AS $$
    BEGIN
      PERFORM pg_sleep(0.2);
      INSERT INTO completed_job_saves (id) VALUES (NEW.id);
      RETURN NEW;
    END $$;
    CREATE TRIGGER delay_completed_job_save AFTER UPDATE ON entries
    FOR EACH ROW WHEN (NEW.`+string(kind)+`_status = 'ok' AND OLD.`+string(kind)+`_status = 'processing')
    EXECUTE FUNCTION delay_completed_job_save();`)
			if err != nil {
				t.Fatal(err)
			}
			var calls int
			var providerDeadline time.Time
			nearDeadline := func(ctx context.Context) {
				calls++
				var ok bool
				providerDeadline, ok = ctx.Deadline()
				if !ok {
					t.Fatal("provider context has no deadline")
				}
				time.Sleep(max(0, time.Until(providerDeadline)-50*time.Millisecond))
			}
			enrich := fakeEnricher{call: func(ctx context.Context, sourceURL string) (*enricher.Result, error) {
				nearDeadline(ctx)
				return &enricher.Result{CanonicalURL: sourceURL, Domain: "example.test", SourceType: model.SourceTypeArticle, Title: "saved enrichment"}, nil
			}}
			summarize := fakeSummarizer{call: func(ctx context.Context, _ summarizer.Input) (*summarizer.Result, error) {
				nearDeadline(ctx)
				return &summarizer.Result{Text: "saved summary", Provider: "fake", Model: "fake", Version: "1", GeneratedAt: time.Now()}, nil
			}}
			// The example.test URL should reach the fallback.
			registry := enricher.NewRegistry(enrich, enricher.NewPodcastEnricher())
			worker := New(repo, repository.NewSummaryCacheRepository(pool), registry, summarize, Config{BatchSize: 1})
			worker.processingTimeout = 500 * time.Millisecond
			process := func(ctx context.Context) { worker.process(ctx, kind) }
			process(context.Background())
			if !time.Now().After(providerDeadline) {
				t.Fatal("save did not extend beyond provider deadline")
			}
			entry, err := repo.GetByID(context.Background(), id)
			if err != nil {
				t.Fatal(err)
			}
			status, result := entry.EnrichmentStatus, entry.Domain
			expected := "example.test"
			if kind == repository.SummaryJob {
				status, result, expected = entry.SummaryStatus, entry.SummaryText, "saved summary"
			}
			if status != model.StatusOK || result == nil || *result != expected {
				t.Fatalf("result not saved: status=%s result=%v", status, result)
			}
			// Once saved, a later processing pass must not call the provider again.
			process(context.Background())
			var saves int
			if err := pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM completed_job_saves WHERE id = $1`, id).Scan(&saves); err != nil {
				t.Fatal(err)
			}
			if calls != 1 || saves != 1 {
				t.Fatalf("provider calls=%d committed saves=%d; want one of each", calls, saves)
			}
		})
	}
}
