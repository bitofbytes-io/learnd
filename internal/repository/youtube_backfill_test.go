package repository

import (
	"sync"
	"testing"
	"time"

	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/takeout"
	"github.com/drywaters/learnd/internal/testdb"
	"github.com/google/uuid"
)

func TestYouTubeBackfillSelectsMissingStages(t *testing.T) {
	ctx := t.Context()
	pool := testdb.New(t)
	repo := NewEntryRepository(pool)
	opts := model.YouTubeBackfill{YouTube: true, Gemini: true}
	const video = "https://youtu.be/TestVideo_1"
	seed := func(url, sourceType, enrichment, summary, description, text string, force bool) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		err := pool.QueryRow(ctx, `INSERT INTO entries
            (source_url, normalized_url, source_type, enrichment_status, summary_status, title, description, summary_text, summary_force_refresh)
            VALUES ($1,$1,$2,$3,$4,'My title',$5,$6,$7) RETURNING id`, url, sourceType, enrichment, summary, description, text, force).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	both := seed(video, "youtube", "skipped", "skipped", "", "", false)
	fetch := seed(video, "youtube", "ok", "ok", " \t", "My summary", false)
	summary := seed(video, "youtube", "ok", "skipped", "My description", "  ", false)
	untouched := []uuid.UUID{
		seed(video, "youtube", "ok", "ok", "My description", "My summary", false),
		seed(video, "youtube", "processing", "pending", "", "", false),
		seed(video, "youtube", "ok", "processing", "", "", false),
		seed(video, "youtube", "pending", "pending", "", "", false),
		seed(video, "youtube", "ok", "failed", "", "", true),
		seed("https://example.test/?link="+video, "youtube", "skipped", "skipped", "", "", false),
		seed(video, "article", "skipped", "skipped", "", "", false),
	}
	for _, tc := range []struct {
		opts           model.YouTubeBackfill
		fetch, summary int
	}{
		{model.YouTubeBackfill{}, 0, 0},
		{model.YouTubeBackfill{YouTube: true}, 2, 0},
		{model.YouTubeBackfill{Gemini: true}, 0, 1},
		{opts, 2, 2},
	} {
		got, err := repo.YouTubeBackfillStatus(ctx, tc.opts)
		if err != nil || got.Remaining != 0 || got.Fetches != tc.fetch || got.Summaries != tc.summary {
			t.Fatalf("preview with %+v: %+v, %v", tc.opts, got, err)
		}
	}
	if err := repo.StartYouTubeBackfill(ctx, opts); err != nil {
		t.Fatal(err)
	}
	check := func(id uuid.UUID, fetch, summary bool) {
		t.Helper()
		e := testdb.RequireEntry(t, repo, id)
		if (e.EnrichmentStatus == model.StatusBackfillPending) != fetch || (e.SummaryStatus == model.StatusBackfillPending) != summary {
			t.Errorf("wrong backfill stages for %+v", e)
		}
	}
	check(both, true, true)
	check(fetch, true, false)
	check(summary, false, true)
	for _, id := range untouched {
		check(id, false, false)
	}
	// A user-written summary wins even while its entry is still waiting.
	custom := "My own"
	if _, err := repo.Update(ctx, both, &model.UpdateEntryInput{SummaryText: model.Some(&custom)}); err != nil {
		t.Fatal(err)
	}
	check(both, true, false)
	if err := repo.ResetSummary(ctx, summary); err != nil {
		t.Fatal(err)
	}
	check(summary, false, false)
	claim, err := repo.ClaimJob(ctx, SummaryJob)
	if err != nil || claim == nil || claim.Entry.ID != summary || !claim.ForceRefresh {
		t.Fatalf("manual refresh: %+v %v", claim, err)
	}
}

func TestYouTubeBackfillSharedGateAndSnapshot(t *testing.T) {
	ctx := t.Context()
	pool := testdb.New(t)
	repo := NewEntryRepository(pool)
	opts := model.YouTubeBackfill{YouTube: true, Gemini: true, Interval: time.Minute}
	events := make([]takeout.Event, 125)
	for i := range events {
		events[i] = takeout.Event{URL: "https://www.youtube.com/watch?v=TestVideo_1", OccurredAt: time.Unix(int64(i), 0)}
	}
	if _, err := repo.ImportYouTubeHistory(ctx, events, true); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if err := repo.StartYouTubeBackfill(ctx, opts); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	running, err := repo.YouTubeBackfillStatus(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.PauseYouTubeBackfill(ctx, true, running.Revision); err != nil {
		t.Fatal(err)
	}
	events[0].OccurredAt = time.Now()
	if _, err := repo.ImportYouTubeHistory(ctx, events[:1], true); err != nil {
		t.Fatal(err)
	}
	if err := repo.StartYouTubeBackfill(ctx, opts); err != nil {
		t.Fatal(err)
	}
	got, err := repo.YouTubeBackfillStatus(ctx, opts)
	if err != nil || !got.Paused || got.Remaining != 125 || got.Total != 125 {
		t.Fatalf("snapshot: %+v %v", got, err)
	}
	blocked := func() {
		t.Helper()
		if _, claim, err := repo.ClaimYouTubeBackfill(ctx, opts); err != nil || claim != nil {
			t.Fatalf("unexpected claim %+v %v", claim, err)
		}
	}
	blocked()
	if err := repo.PauseYouTubeBackfill(ctx, false, got.Revision); err != nil {
		t.Fatal(err)
	}
	if _, claim, err := repo.ClaimYouTubeBackfill(ctx, model.YouTubeBackfill{Gemini: true}); err != nil || claim != nil {
		t.Fatal("unconfigured worker claimed a fetch")
	}
	if claim, err := repo.ClaimJob(ctx, EnrichmentJob); err != nil || claim != nil {
		t.Fatal("regular queue claimed backfill")
	}
	normal := seedJob(t, pool, false)
	if claim, err := repo.ClaimJob(ctx, EnrichmentJob); err != nil || claim == nil || claim.Entry.ID != normal {
		t.Fatal("ordinary capture blocked")
	}
	claims := make(chan *JobClaim, 3)
	for range 3 {
		wg.Go(func() {
			kind, claim, err := repo.ClaimYouTubeBackfill(ctx, opts)
			if err != nil {
				t.Error(err)
			}
			if claim != nil {
				if kind != EnrichmentJob || !claim.Backfill {
					t.Error("unexpected job")
				}
				claims <- claim
			}
		})
	}
	wg.Wait()
	if len(claims) != 1 {
		t.Fatalf("got %d concurrent claims", len(claims))
	}
	first := <-claims
	// Pre-012 workers only recognize pending and processing. Even an expired
	// backfill lease must stay invisible to them during a rollback.
	var visible int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM entries WHERE source_type='youtube' AND
        (enrichment_status IN ('pending','processing') OR summary_status IN ('pending','processing'))`).Scan(&visible); err != nil || visible != 0 {
		t.Fatalf("older workers could see %d backfill entries: %v", visible, err)
	}
	var delay bool
	if err := pool.QueryRow(ctx, "SELECT next_at > NOW() + interval '55 seconds' FROM youtube_backfill").Scan(&delay); err != nil || !delay {
		t.Fatalf("missing configured delay: %v", err)
	}
	if _, err := pool.Exec(ctx, "UPDATE youtube_backfill SET next_at = NOW()"); err != nil {
		t.Fatal(err)
	}
	blocked() // still leased
	if _, err := pool.Exec(ctx, "UPDATE entries SET enrichment_lease_expires_at = NOW() WHERE id=$1", first.Entry.ID); err != nil {
		t.Fatal(err)
	}
	if c, err := repo.ClaimJob(ctx, EnrichmentJob); err != nil || c != nil {
		t.Fatal("regular worker reclaimed expired backfill")
	}
	kind, claim, err := repo.ClaimYouTubeBackfill(ctx, opts)
	if err != nil || kind != EnrichmentJob || claim == nil || claim.Entry.ID != first.Entry.ID || claim.Token == first.Token {
		t.Fatalf("bad reclaim %+v %v", claim, err)
	}
	if err := repo.HoldLimitedBackfill(ctx, kind, first); err != nil {
		t.Fatal(err)
	}
	if err := repo.FinishJob(ctx, kind, claim, model.StatusFailed, nil); err != nil {
		t.Fatal(err)
	}
	blocked() // cooldown still applies after a failure
	got, err = repo.YouTubeBackfillStatus(ctx, opts)
	if err != nil || got.Remaining != 124 || got.Paused {
		t.Fatalf("failed enrichment left blocked work: %+v %v", got, err)
	}
	// Revoking a lease must preserve the user's change and still let the
	// latest provider denial pause the rest of this run.
	if _, err := pool.Exec(ctx, "UPDATE youtube_backfill SET next_at=NOW()"); err != nil {
		t.Fatal(err)
	}
	kind, claim, err = repo.ClaimYouTubeBackfill(ctx, opts)
	if err != nil || claim == nil {
		t.Fatalf("missing claim: %v", err)
	}
	if _, err := repo.Delete(ctx, claim.Entry.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.HoldLimitedBackfill(ctx, kind, claim); err != nil {
		t.Fatal(err)
	}
	got, err = repo.YouTubeBackfillStatus(ctx, opts)
	if err != nil || !got.Paused || !got.Limited || got.Remaining != 123 {
		t.Fatalf("lost provider denial after deletion: %+v %v", got, err)
	}
}

func TestYouTubeBackfillFetchesDescriptionWhileGeminiDisabled(t *testing.T) {
	ctx := t.Context()
	pool := testdb.New(t)
	repo := NewEntryRepository(pool)
	var id uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO entries (source_url, normalized_url, source_type, title, enrichment_status)
        VALUES ($1, $1, 'youtube', 'Saved title', 'ok') RETURNING id`, "https://youtu.be/TestVideo_1").Scan(&id); err != nil {
		t.Fatal(err)
	}
	opts := model.YouTubeBackfill{YouTube: true, Gemini: true}
	preview, err := repo.YouTubeBackfillStatus(ctx, opts)
	if err != nil || preview.Fetches != 0 || preview.Summaries != 0 {
		t.Fatalf("eligible regular summary should be left alone: %+v %v", preview, err)
	}
	opts.Gemini = false
	preview, err = repo.YouTubeBackfillStatus(ctx, opts)
	if err != nil || preview.Fetches != 1 || preview.Summaries != 0 {
		t.Fatalf("expected only a YouTube lookup: %+v %v", preview, err)
	}
	if err := repo.StartYouTubeBackfill(ctx, opts); err != nil {
		t.Fatal(err)
	}
	kind, claim, err := repo.ClaimYouTubeBackfill(ctx, opts)
	if err != nil || claim == nil || kind != EnrichmentJob || claim.Entry.ID != id {
		t.Fatalf("missing fetch: %+v %v", claim, err)
	}
	if err := repo.CompleteEnrichment(ctx, claim, &EnrichmentResult{Description: "Video description"}); err != nil {
		t.Fatal(err)
	}
	e := testdb.RequireEntry(t, repo, id)
	if e.SummaryStatus != model.StatusPending || e.Description == nil || *e.Description != "Video description" {
		t.Fatalf("expected saved description with regular summary still pending: %+v", e)
	}
}
