package worker

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/drywaters/learnd/internal/enricher"
	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/repository"
	"github.com/drywaters/learnd/internal/summarizer"
	"github.com/drywaters/learnd/internal/takeout"
	"github.com/drywaters/learnd/internal/testdb"
	"google.golang.org/genai"
)

func TestBackfillTakeoutThroughWorker(t *testing.T) {
	ctx := t.Context()
	pool := testdb.New(t)
	repo := repository.NewEntryRepository(pool)
	opts := model.YouTubeBackfill{YouTube: true, Gemini: true}
	const url = "https://www.youtube.com/watch?v=TestVideo_1"
	events := []takeout.Event{
		{URL: url, Title: "My title", OccurredAt: time.Unix(100, 0)},
		{URL: url, Title: "My title", OccurredAt: time.Unix(200, 0)},
	}
	if _, err := repo.ImportYouTubeHistory(ctx, events, true); err != nil {
		t.Fatal(err)
	}
	if err := repo.StartYouTubeBackfill(ctx, opts); err != nil {
		t.Fatal(err)
	}
	fetches, summaries := 0, 0
	registry := enricher.NewRegistry(fakeEnricher{call: func(_ context.Context, source string) (*enricher.Result, error) {
		fetches++
		if source != url {
			t.Fatalf("unexpected URL %q", source)
		}
		if fetches == 1 {
			return nil, fmt.Errorf("quota: %w", enricher.ErrYouTubeLimited)
		}
		runtime := 345
		return &enricher.Result{CanonicalURL: url, SourceType: model.SourceTypeYouTube, Title: "Provider title", Description: "Fresh description", RuntimeSeconds: &runtime}, nil
	}})
	sum := fakeSummarizer{call: func(_ context.Context, in summarizer.Input) (*model.Summary, error) {
		summaries++
		if in.Title != "My title" || in.Description != "Fresh description" {
			t.Fatalf("wrong input: %+v", in)
		}
		if summaries == 1 {
			return nil, fmt.Errorf("quota: %w", genai.APIError{Code: http.StatusTooManyRequests})
		}
		return &model.Summary{Text: "Fresh summary", Provider: "fake", Model: "fake", Version: "1", GeneratedAt: time.Now()}, nil
	}}
	w := New(repo, registry, sum, Config{Backfill: opts})
	tick := func() {
		t.Helper()
		if _, err := pool.Exec(ctx, "UPDATE youtube_backfill SET next_at=NOW()"); err != nil {
			t.Fatal(err)
		}
		w.processBackfill(ctx)
	}
	checkPaused := func() {
		t.Helper()
		tick()
		s, err := repo.YouTubeBackfillStatus(ctx, opts)
		if err != nil || !s.Paused || !s.Limited || s.Remaining != 2 {
			t.Fatalf("expected quota pause %+v %v", s, err)
		}
		if err := repo.PauseYouTubeBackfill(ctx, false, s.Revision); err != nil {
			t.Fatal(err)
		}
		tick()
	}
	tick()        // YouTube quota error
	checkPaused() // resume and complete fetch
	w.process(ctx, repository.SummaryJob)
	w.processBackfill(ctx)
	if fetches != 2 || summaries != 0 {
		t.Fatal("summary bypassed the cooldown")
	}
	tick()        // Gemini quota error
	checkPaused() // resume and complete summary
	tick()        // rewatch
	tick()        // cache hit
	if fetches != 3 || summaries != 2 {
		t.Fatalf("unexpected calls: %d fetches and %d summaries", fetches, summaries)
	}
	entries, err := repo.List(ctx, repository.ListOptions{})
	if err != nil || len(entries) != 2 {
		t.Fatalf("list: %v %v", entries, err)
	}
	for i, e := range entries {
		if e.OccurredAt == nil || !e.OccurredAt.Equal(events[1-i].OccurredAt) || e.TimeSpentSeconds != nil ||
			e.RuntimeSeconds == nil || *e.RuntimeSeconds != 345 || e.Description == nil || *e.Description != "Fresh description" ||
			e.SummaryText == nil || *e.SummaryText != "Fresh summary" || e.EnrichmentStatus != model.StatusOK || e.SummaryStatus != model.StatusOK {
			t.Fatalf("wrong entry %+v", e)
		}
	}
	if err := repo.StartYouTubeBackfill(ctx, opts); err != nil {
		t.Fatal(err)
	}
	s, err := repo.YouTubeBackfillStatus(ctx, opts)
	if err != nil || s.Remaining != 0 || s.Fetches+s.Summaries != 0 {
		t.Fatalf("completed entries requeued: %+v %v", s, err)
	}
}

func TestBackfillProvidersEnabledSeparately(t *testing.T) {
	ctx := t.Context()
	pool := testdb.New(t)
	repo := repository.NewEntryRepository(pool)
	const url = "https://www.youtube.com/watch?v=TestVideo_1"
	if _, err := repo.ImportYouTubeHistory(ctx, []takeout.Event{{URL: url, OccurredAt: time.Now()}}, true); err != nil {
		t.Fatal(err)
	}
	entries, err := repo.List(ctx, repository.ListOptions{})
	if err != nil || len(entries) != 1 {
		t.Fatalf("list: %v %v", entries, err)
	}
	id := entries[0].ID
	fetch := model.YouTubeBackfill{YouTube: true}
	if err := repo.StartYouTubeBackfill(ctx, fetch); err != nil {
		t.Fatal(err)
	}
	registry := enricher.NewRegistry(fakeEnricher{call: func(context.Context, string) (*enricher.Result, error) {
		return &enricher.Result{CanonicalURL: url, SourceType: model.SourceTypeYouTube, Title: "Fetched title", Description: "Saved description"}, nil
	}})
	// Stop the YouTube-only worker before the one-shot Gemini tick. Its
	// polling loop can otherwise hold the shared gate during that tick.
	func() {
		w := New(repo, registry, nil, Config{Backfill: fetch, Interval: 10 * time.Millisecond})
		w.Start(ctx)
		defer w.Stop()
		deadline := time.Now().Add(5 * time.Second)
		for {
			entry := testdb.RequireEntry(t, repo, id)
			if entry.EnrichmentStatus == model.StatusOK {
				if entry.SummaryStatus != model.StatusSkipped {
					t.Fatalf("summary queued while disabled: %+v", entry)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("worker did not fetch metadata")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	sum := model.YouTubeBackfill{Gemini: true}
	if err := repo.StartYouTubeBackfill(ctx, sum); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE youtube_backfill SET next_at = NOW()"); err != nil {
		t.Fatal(err)
	}
	if status, err := repo.YouTubeBackfillStatus(ctx, fetch); err != nil || !status.Waiting || status.Remaining != 1 {
		t.Fatalf("missing provider should leave work waiting: %+v, %v", status, err)
	}
	provider := fakeSummarizer{call: func(_ context.Context, in summarizer.Input) (*model.Summary, error) {
		if in.Description != "Saved description" {
			t.Fatalf("missing saved description: %+v", in)
		}
		return &model.Summary{Text: "Summary", Provider: "fake", Model: "fake", Version: "1", GeneratedAt: time.Now()}, nil
	}}
	New(repo, nil, provider, Config{Backfill: sum}).processBackfill(ctx)
	if entry := testdb.RequireEntry(t, repo, id); entry.SummaryStatus != model.StatusOK || entry.SummaryText == nil || *entry.SummaryText != "Summary" {
		t.Fatalf("summary not saved: %+v", entry)
	}
}
