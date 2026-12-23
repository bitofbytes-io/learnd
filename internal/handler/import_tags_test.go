package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/drywaters/learnd/internal/repository"
	"github.com/drywaters/learnd/internal/summarizer"
)

type classifyFunc func(context.Context, []summarizer.Video) ([]string, error)

func (f classifyFunc) ClassifyVideos(ctx context.Context, v []summarizer.Video) ([]string, error) {
	return f(ctx, v)
}

func TestTagImportsScopedAndPaced(t *testing.T) {
	h, pool := newReportTestHandler(t)
	ctx := t.Context()
	_, err := pool.Exec(ctx, `INSERT INTO entries(source_url,normalized_url,title,source_type,tag,occurred_at,youtube_takeout_at,summary_text)
 SELECT 'url'||i,'url'||i,'title'||i, CASE WHEN i=22 THEN 'article' ELSE 'youtube' END,
 CASE WHEN i=23 THEN 'manual' END,
 CASE WHEN i=24 THEN '2025-12-01' ELSE '2026-03-10 13:00' END::timestamptz + i*interval '1 second',
 CASE WHEN i<>25 THEN '2026-03-10'::timestamptz END,'original'
 FROM generate_series(1,25) AS i`)
	if err != nil {
		t.Fatal(err)
	}
	const query = "?start=2026-03-10&end=2026-03-10"
	run := func() string {
		rec := httptest.NewRecorder()
		h.TagImports(rec, httptest.NewRequest(http.MethodPost, "/api/reports/tag-imports"+query, nil))
		return rec.Body.String()
	}
	calls := 0
	h.Classifier = classifyFunc(func(ctx context.Context, v []summarizer.Video) ([]string, error) {
		calls++
		if calls > 1 {
			return nil, errors.New("quota")
		}
		if len(v) != 20 || v[0].Title != "title21" || v[19].Title != "title2" || v[1].Summary != "original" {
			t.Fatalf("batch: %+v", v)
		}
		if _, err := repository.NewEntryRepository(pool).ReserveImports(ctx, midday("2026-03-09"), midday("2026-03-11"), 20); !errors.Is(err, repository.ErrTagLimit) {
			t.Fatalf("parallel reservation: %v", err)
		}
		if _, err := pool.Exec(ctx, `UPDATE entries SET tag='manual' WHERE title='title2'`); err != nil {
			t.Fatal(err)
		}
		tags := make([]string, len(v))
		for i := range tags {
			tags[i] = "tech"
		}
		return tags, nil
	})
	if body := serveReport(h.GetReport, "/api/reports"+query).Body.String(); !strings.Contains(body, "Tag 20 YouTube entries") || calls != 0 {
		t.Fatal("expected opt-in batch")
	}
	if body := run(); !strings.Contains(body, "Tagged 19 of 20") || !strings.Contains(body, "Tag 1 YouTube entry") {
		t.Fatalf("unexpected result: %s", body)
	}
	if !strings.Contains(run(), "cooling down") || calls != 1 {
		t.Fatal("cooldown did not block a second call")
	}
	var tagged, manual, unchanged int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER(WHERE tag='tech'),count(*) FILTER(WHERE tag='manual'), count(*) FILTER(WHERE summary_text='original') FROM entries`).Scan(&tagged, &manual, &unchanged); err != nil || tagged != 19 || manual != 2 || unchanged != 25 {
		t.Fatalf("tagged %d manual %d unchanged %d err %v", tagged, manual, unchanged, err)
	}
	if _, err := pool.Exec(ctx, "UPDATE import_tag_limit SET next_at=now()"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(run(), "No tags changed") || calls != 2 {
		t.Fatal("provider failure")
	}
	var paused bool
	if err := pool.QueryRow(ctx, "SELECT next_at > now()+interval '14 minutes' FROM import_tag_limit").Scan(&paused); err != nil || !paused {
		t.Fatalf("missing failure cooldown: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE import_tag_limit SET next_at=now(), attempts=array_fill(now()-interval '1 hour',ARRAY[10])`); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(run(), "daily limit") || calls != 2 {
		t.Fatal("rolling limit did not block a call")
	}
}
