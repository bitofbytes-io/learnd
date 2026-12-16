package server

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/repository"
)

func TestYouTubeImportAndActivityTimeThroughRouter(t *testing.T) {
	router, repo := newTestRouter(t)
	const route = "/imports/youtube"
	const syntheticURL = "https://www.youtube.com/watch?v=TestVideo_1"
	activity := func(text string) string {
		return `<div class="outer-cell"><div class="content-cell">` + text + `</div></div>`
	}
	row := func(video, ts string) string {
		return activity(fmt.Sprintf(`Watched <a href="%s">Synthetic title</a><br>Dec 16, 2026, 10:04:%s AM EST`, video, ts))
	}
	archive := row(syntheticURL, "01") + row("https://youtu.be/TestVideo_1", "01") +
		row(syntheticURL, "02") + row(syntheticURL, "03") + activity("Watched a removed video")
	request := func(req *http.Request, auth bool) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		if auth {
			req.Header.Set("Authorization", "Bearer "+testAPIToken)
		}
		router.ServeHTTP(rec, req)
		return rec
	}
	upload := func(mode, source, token string, auth bool) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mp := multipart.NewWriter(&body)
		file, err := mp.CreateFormFile("history", "watch-history.html")
		if err == nil {
			_, err = file.Write([]byte(source))
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := mp.WriteField("action", mode); err != nil {
			t.Fatal(err)
		}
		if err := mp.WriteField("preview_proof", token); err != nil {
			t.Fatal(err)
		}
		if err := mp.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, route, &body)
		req.Header.Set("Content-Type", mp.FormDataContentType())
		req.Header.Set("HX-Request", "true")
		req.Header.Set("HX-Target", "youtube-import-result")
		return request(req, auth)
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
	ctx := context.Background()
	count := func(want int) {
		t.Helper()
		n, err := repo.CountFiltered(ctx, repository.ListOptions{})
		if err != nil || n != want {
			t.Fatalf("count = %d, %v, want %d", n, err, want)
		}
	}
	form := func(method, path string, values url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return request(req, true)
	}
	assertContent(request(httptest.NewRequest(http.MethodGet, route, nil), true), 200, "Preview", "Takeout HTML file")
	// Cookie-less writes are denied, even with an otherwise valid upload.
	assertContent(upload("apply", archive, "", false), 403)
	assertContent(upload("apply", archive, "", true), 422, "Preview this same file")
	count(0)

	assertContent(form(http.MethodPost, "/api/entries", url.Values{
		"url": {"https://youtu.be/TestVideo_1?si=synthetic"}, "occurred_at": {"2026-12-16T15:04:03Z"},
	}), 200, "Watched/listened:", "15:04:03Z")
	assertContent(form(http.MethodPost, "/api/entries", url.Values{
		"url": {"https://example.test/invalid"}, "occurred_at": {"garbage"},
	}), 422, "invalid watched/listened")
	count(1)
	preview := upload("preview", archive, "", true)
	assertContent(preview, 200, "Ready to add: 2", "Repeated: 2", "Skipped: 1", "Row 5:", "3:04:01 PM UTC")
	if preview.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("private preview must not be cached")
	}
	count(1)
	match := regexp.MustCompile(`name="preview_proof" value="([a-f0-9]{64})"`).FindStringSubmatch(preview.Body.String())
	if len(match) != 2 {
		t.Fatalf("no preview proof in %q", preview.Body.String())
	}
	proof := match[1]
	assertContent(upload("apply", archive+" ", proof, true), 422, "Preview this same file")
	count(1)
	// Both concurrent explicit applies are safe; only one can add new rows.
	var wg sync.WaitGroup
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		wg.Go(func() { responses <- upload("apply", archive, proof, true) })
	}
	wg.Wait()
	close(responses)
	adds := 0
	for rec := range responses {
		assertContent(rec, 200, "Skipped: 1")
		if strings.Contains(rec.Body.String(), "Added: 2") {
			adds++
		} else {
			assertContent(rec, 200, "Added: 0", "Repeated: 4")
		}
	}
	if adds != 1 {
		t.Fatalf("exactly one import should insert the two unique rows, got %d", adds)
	}
	count(3)
	assertContent(upload("apply", archive, proof, true), 200, "Added: 0", "Repeated: 4")

	entries, err := repo.List(ctx, repository.ListOptions{})
	if err != nil || len(entries) != 3 {
		t.Fatalf("entries = %v, %v", entries, err)
	}
	for i, entry := range entries {
		if entry.OccurredAt == nil || entry.OccurredAt.Second() != 3-i || entry.CreatedAt.Equal(*entry.OccurredAt) {
			t.Fatalf("entry out of order or activity and creation were conflated: %+v", entry)
		}
		if i > 0 && (entry.YouTubeTakeoutAt == nil || entry.TimeSpentSeconds != nil || entry.RuntimeSeconds != nil ||
			entry.EnrichmentStatus != model.StatusSkipped || entry.SummaryStatus != model.StatusSkipped) {
			t.Fatalf("import invented time or queued outside lookups: %+v", entry)
		}
	}
	path := "/api/reports/export?start=2026-12-16&end=2026-12-16"
	rec := request(httptest.NewRequest(http.MethodGet, path, nil), true)
	assertContent(rec, 200, "Watched/listened at,Created at", "2026-12-16T15:04:01Z")
	records, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil || len(records) != 4 || records[3][5] != "" ||
		records[3][0] != "2026-12-16" || records[3][9] != "2026-12-16T15:04:01Z" ||
		records[3][10] != entries[2].CreatedAt.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("unexpected imported report CSV: %q, %v", records, err)
	}
	assertContent(request(httptest.NewRequest(http.MethodGet, "/api/reports?start=2026-12-16&end=2026-12-16", nil), true), 200, "Total Entries", "No time tracked in this range.")
	// A correction changes report dates without changing the original import identity.
	editPath := "/api/entries/" + entries[2].ID.String()
	assertContent(form(http.MethodPut, editPath, url.Values{"occurred_at": {"2026-01-03T08:00:00Z"}}), 200)
	assertContent(upload("apply", archive, proof, true), 200, "Added: 0", "Repeated: 4")
	assertContent(form(http.MethodPut, editPath, url.Values{"occurred_at": {""}}), 200)
	updated, err := repo.GetByID(ctx, entries[2].ID)
	if err != nil || updated.OccurredAt != nil || !updated.CreatedAt.Equal(entries[2].CreatedAt) {
		t.Fatalf("clearing activity should restore creation fallback: %+v, %v", updated, err)
	}
}
