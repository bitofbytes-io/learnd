package server

import (
	"encoding/csv"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/drywaters/learnd/internal/config"
	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/repository"
	"github.com/drywaters/learnd/internal/testdb"
)

func TestRetiredYouTubeTools(t *testing.T) {
	cfg := &config.Config{APIToken: testAPIToken, Location: time.UTC}
	router := New(cfg, nil, nil, false).Router()
	for _, path := range []string{"/imports/youtube", "/imports/youtube/backfill"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			req := httptest.NewRequest(method, path, nil)
			req.Header.Set("Authorization", "Bearer "+testAPIToken)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s %s returned %d, want 404", method, path, rec.Code)
			}
		}
	}
}

func TestActivityTimeWithHistoricalYouTubeEntries(t *testing.T) {
	pool := testdb.New(t)
	repo := repository.NewEntryRepository(pool)
	cfg := &config.Config{APIToken: testAPIToken, SecureCookies: true, Location: time.UTC}
	router := New(cfg, repo, pool, false).Router()
	request := func(req *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req.Header.Set("Authorization", "Bearer "+testAPIToken)
		router.ServeHTTP(rec, req)
		return rec
	}
	assertContent := func(rec *httptest.ResponseRecorder, status int, want ...string) {
		t.Helper()
		if rec.Code != status {
			t.Fatalf("status = %d, want %d: %s", rec.Code, status, rec.Body.String())
		}
		for _, part := range want {
			if !strings.Contains(rec.Body.String(), part) {
				t.Fatalf("missing %q: %s", part, rec.Body.String())
			}
		}
	}
	ctx := t.Context()
	form := func(method, path string, values url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return request(req)
	}
	assertContent(form(http.MethodPost, "/api/entries", url.Values{
		"url": {"https://youtu.be/TestVideo_1?si=synthetic"}, "occurred_at": {"2026-12-16T15:04:03Z"},
	}), 200, "Watched/listened:", "15:04:03Z")
	assertContent(form(http.MethodPost, "/api/entries", url.Values{
		"url": {"https://example.test/invalid"}, "occurred_at": {"garbage"},
	}), 422, "invalid watched/listened")
	// Simulate two completed imports of the same video at different times.
	if _, err := pool.Exec(ctx, `
        INSERT INTO entries
        (source_url, normalized_url, source_type, title, occurred_at, youtube_takeout_at,
         enrichment_status, summary_status, description, summary_text, runtime_seconds)
        SELECT $1, $1, 'youtube', 'Synthetic title', instant, instant, 'ok', 'ok',
               'Saved description', 'Saved summary', 600
        FROM generate_series('2026-12-16T15:04:01Z'::timestamptz,
                             '2026-12-16T15:04:02Z'::timestamptz, '1 second') AS instant`,
		"https://www.youtube.com/watch?v=TestVideo_1"); err != nil {
		t.Fatal(err)
	}
	entries, err := repo.List(ctx, repository.ListOptions{})
	if err != nil || len(entries) != 3 {
		t.Fatalf("entries = %v, %v", entries, err)
	}
	assertTakeoutTime := func(original model.Entry) {
		t.Helper()
		var takeoutAt time.Time
		if err := pool.QueryRow(ctx, `SELECT youtube_takeout_at FROM entries WHERE id = $1`, original.ID).Scan(&takeoutAt); err != nil {
			t.Fatal(err)
		}
		if !takeoutAt.Equal(*original.OccurredAt) {
			t.Fatalf("youtube_takeout_at = %v, want %v", takeoutAt, original.OccurredAt)
		}
	}
	for i, entry := range entries {
		if entry.OccurredAt == nil || entry.OccurredAt.Second() != 3-i || entry.CreatedAt.Equal(*entry.OccurredAt) {
			t.Fatalf("entry out of order or activity and creation were conflated: %+v", entry)
		}
		if i == 0 {
			continue
		}
		assertTakeoutTime(entry)
		if entry.TimeSpentSeconds != nil || entry.EnrichmentStatus != model.StatusOK || entry.SummaryStatus != model.StatusOK {
			t.Fatalf("unexpected historical watch: %+v", entry)
		}
	}
	path := "/api/reports/export?start=2026-12-16&end=2026-12-16"
	rec := request(httptest.NewRequest(http.MethodGet, path, nil))
	assertContent(rec, 200, "Watched/listened at,Created at", "2026-12-16T15:04:01Z")
	records, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil || len(records) != 4 || records[3][5] != "10" ||
		records[3][0] != "2026-12-16" || records[3][9] != "2026-12-16T15:04:01Z" ||
		records[3][10] != entries[2].CreatedAt.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("unexpected imported report CSV: %q, %v", records, err)
	}
	assertContent(request(httptest.NewRequest(http.MethodGet, "/api/reports?start=2026-12-16&end=2026-12-16", nil)), 200, "Total Entries", "Includes 20 min estimated")
	// A correction changes report dates without changing the original import identity.
	editPath := "/api/entries/" + entries[2].ID.String()
	assertContent(form(http.MethodPut, editPath, url.Values{"occurred_at": {"2026-01-03T08:00:00Z"}}), 200)
	assertContent(form(http.MethodPut, editPath, url.Values{"occurred_at": {""}}), 200)
	assertTakeoutTime(entries[2])
	updated := testdb.RequireEntry(t, repo, entries[2].ID)
	if updated.OccurredAt != nil || !updated.CreatedAt.Equal(entries[2].CreatedAt) ||
		updated.Description == nil || *updated.Description != "Saved description" ||
		updated.SummaryText == nil || *updated.SummaryText != "Saved summary" {
		t.Fatalf("clearing activity should restore creation fallback: %+v", updated)
	}
}
