package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/repository"
	"github.com/google/uuid"
)

func TestStatusRemovesRowsThatLeaveTheDashboardFilter(t *testing.T) {
	id := uuid.New()
	mock := &mockEntryRepo{
		entry: createTestEntry(id), // successfully enriched as an article
		countFilteredFn: func(_ context.Context, opts repository.ListOptions) (int, error) {
			if opts.ID == nil || *opts.ID != id {
				t.Fatalf("CountFiltered() id = %v, want %s", opts.ID, id)
			}
			if opts.Query != nil && *opts.Query == "broken" {
				return 0, errors.New("database error")
			}
			if opts.Failed || (opts.SourceType != nil && *opts.SourceType != model.SourceTypeArticle) {
				return 0, nil
			}
			return 1, nil
		},
		countFailedJobsFn: func(context.Context) (repository.FailedJobs, error) {
			return repository.FailedJobs{Enrichment: 1, Entries: 1}, nil
		},
	}
	router := setupTestHandler(mock, false)

	for currentURL, wantRow := range map[string]bool{
		"https://learnd.test/?type=other":           false,
		"https://learnd.test/?status=failed":        false,
		"https://learnd.test/?type=article":         true,
		"https://learnd.test/?q=test":               true,
		"https://learnd.test/?q=broken":             true, // a failed check keeps the row
		"https://learnd.test/":                      true,
		"https://learnd.test/entries/x/edit?type=x": true,
	} {
		req := httptest.NewRequest(http.MethodGet, "/entries/"+id.String()+"/status", nil)
		req.Header.Set("HX-Request", "true")
		req.Header.Set("HX-Current-URL", currentURL)
		rec := serveEntry(t, router, req, http.StatusOK)

		body := rec.Body.String()
		if gotRow := strings.Contains(body, `id="entry-`+id.String()+`"`); gotRow != wantRow {
			t.Errorf("Status(%s) rendered row = %v, want %v", currentURL, gotRow, wantRow)
		}
		// The failed count still updates when the row leaves the filter.
		if !strings.Contains(body, `hx-swap-oob="outerHTML"`) || !strings.Contains(body, "1 entry failed to process") {
			t.Errorf("Status(%s) missing out-of-band banner: %s", currentURL, body)
		}
	}
}

func TestRowResponsesRefreshFailedBanner(t *testing.T) {
	id := uuid.New()
	entry := createTestEntry(id)
	entry.EnrichmentStatus = model.StatusProcessing
	statusPath := "/entries/" + id.String() + "/status"
	editLink := "/entries/" + id.String() + "/edit?return_to=%2F%3Fpage%3D2"

	tests := []struct {
		name        string
		method      string
		path        string
		currentURL  string
		failed      repository.FailedJobs
		countErr    error
		wantContain []string
		wantAbsent  []string
	}{
		{
			name: "status polling shows the new count", method: http.MethodGet, path: statusPath,
			currentURL:  "https://learnd.test/?page=2",
			failed:      repository.FailedJobs{Enrichment: 2, Entries: 2},
			wantContain: []string{editLink, "2 entries failed to process", `hx-post="/api/entries/retry-failed"`, `href="/?status=failed"`},
		},
		{
			name: "status hides the banner at zero", method: http.MethodGet, path: statusPath,
			wantAbsent: []string{"failed to process", "retry-failed"},
		},
		{
			name: "status keeps the failed filter link", method: http.MethodGet, path: statusPath,
			currentURL:  "https://learnd.test/?status=failed",
			failed:      repository.FailedJobs{Summary: 1, Entries: 1},
			wantContain: []string{"1 entry failed to process", `href="/"`, "Show all"},
			wantAbsent:  []string{"Show failed"},
		},
		{
			name: "status ignores a count error", method: http.MethodGet, path: statusPath,
			countErr:   errors.New("database error"),
			wantAbsent: []string{"failed to process"},
		},
		{
			name: "refresh enrichment shows the remaining count", method: http.MethodPost,
			path:        "/api/entries/" + id.String() + "/refresh-enrichment",
			currentURL:  "https://learnd.test/?page=2",
			failed:      repository.FailedJobs{Enrichment: 1, Entries: 1},
			wantContain: []string{editLink, "1 entry failed to process"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &mockEntryRepo{
				entry:           entry,
				countFilteredFn: func(context.Context, repository.ListOptions) (int, error) { return 1, nil },
				countFailedJobsFn: func(context.Context) (repository.FailedJobs, error) {
					return tt.failed, tt.countErr
				},
			}
			req := httptest.NewRequest(tt.method, tt.path, nil)
			req.Header.Set("HX-Current-URL", tt.currentURL)
			rec := serveEntry(t, setupTestHandler(mock, false), req, http.StatusOK)

			if mock.getID != id {
				t.Errorf("GetByID(%s), want %s", mock.getID, id)
			}
			if tt.method == http.MethodPost && mock.resetEnrichmentID != id {
				t.Errorf("ResetEnrichment(%s), want %s", mock.resetEnrichmentID, id)
			}
			body := rec.Body.String()
			common := []string{`id="entry-` + id.String() + `"`, `hx-trigger="every 5s"`, `id="failed-jobs-banner"`, `hx-swap-oob="outerHTML"`}
			for _, want := range append(common, tt.wantContain...) {
				if !strings.Contains(body, want) {
					t.Errorf("body missing %q: %s", want, body)
				}
			}
			for _, absent := range tt.wantAbsent {
				if strings.Contains(body, absent) {
					t.Errorf("body contains %q: %s", absent, body)
				}
			}
		})
	}
}
