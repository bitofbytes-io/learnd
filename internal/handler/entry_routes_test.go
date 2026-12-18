package handler

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/repository"
	"github.com/google/uuid"
)

func TestEntryRoutesLookupErrors(t *testing.T) {
	const id = "550e8400-e29b-41d4-a716-446655440099"
	dbErr := errors.New("db down")
	for _, route := range []struct{ method, path, failure string }{
		{http.MethodGet, "/entries/%s/edit", "Failed to get entry"},
		{http.MethodGet, "/entries/%s/status", "Failed to get entry"},
		{http.MethodPut, "/api/entries/%s", "Failed to update entry"},
		{http.MethodDelete, "/api/entries/%s", "Failed to get entry"},
		{http.MethodPost, "/api/entries/%s/refresh-enrichment", "Failed to get entry"},
		{http.MethodPost, "/api/entries/%s/refresh-summary", "Failed to get entry"},
	} {
		for _, tt := range []struct {
			id      string
			err     error
			status  int
			message string
		}{
			{"not-a-uuid", nil, http.StatusBadRequest, "Invalid ID"},
			{id, nil, http.StatusNotFound, "Entry not found"},
			{id, dbErr, http.StatusInternalServerError, route.failure},
		} {
			path := fmt.Sprintf(route.path, tt.id)
			t.Run(route.method+" "+path+" "+tt.message, func(t *testing.T) {
				mock := &mockEntryRepo{getErr: tt.err, updateErr: tt.err}
				req := httptest.NewRequest(route.method, path, nil)
				rec := serveEntry(t, setupTestHandler(mock, false), req, tt.status)
				if !strings.Contains(rec.Body.String(), tt.message) {
					t.Errorf("body = %q, want %q", rec.Body.String(), tt.message)
				}
			})
		}
	}
}

func TestEditPageRejectsEmptyID(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/entries//edit", nil)
	rec := serveEntry(t, setupTestHandler(&mockEntryRepo{}, false), req, http.StatusBadRequest)
	if !strings.Contains(rec.Body.String(), "Invalid ID") {
		t.Errorf("body = %q, want Invalid ID", rec.Body.String())
	}
}

func TestRetryFailed(t *testing.T) {
	tests := []struct {
		name         string
		summaries    bool
		currentURL   string
		requeued     repository.FailedJobs
		repoErr      error
		wantStatus   int
		wantRedirect string
		wantToast    string
	}{
		{name: "requeued returns to the dashboard", summaries: true, currentURL: "https://learnd.test/?tag=go&status=failed",
			requeued: repository.FailedJobs{Enrichment: 2, Summary: 1}, wantStatus: http.StatusOK, wantRedirect: "/?tag=go&status=failed"},
		{name: "not on the dashboard", requeued: repository.FailedJobs{Enrichment: 1}, currentURL: "https://learnd.test/reports",
			wantStatus: http.StatusOK, wantRedirect: "/"},
		{name: "nothing failed", wantStatus: http.StatusOK, wantToast: "No failed entries to retry"},
		{name: "repository error", repoErr: errors.New("db down"), wantStatus: http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &mockEntryRepo{requeued: tt.requeued, retryErr: tt.repoErr}
			req := httptest.NewRequest(http.MethodPost, "/api/entries/retry-failed", nil)
			req.Header.Set("HX-Current-URL", tt.currentURL)
			rec := serveEntry(t, setupTestHandler(mock, tt.summaries), req, tt.wantStatus)
			if mock.includeSummaries != tt.summaries {
				t.Fatalf("includeSummaries = %t, want %t", mock.includeSummaries, tt.summaries)
			}
			if got := rec.Header().Get("HX-Redirect"); got != tt.wantRedirect {
				t.Fatalf("HX-Redirect = %q, want %q", got, tt.wantRedirect)
			}
			if !strings.Contains(rec.Header().Get("HX-Trigger"), tt.wantToast) {
				t.Fatalf("HX-Trigger = %q, want %q", rec.Header().Get("HX-Trigger"), tt.wantToast)
			}
		})
	}
}

func TestDeleteRerendersRemainingDuplicates(t *testing.T) {
	deleted := createTestEntry(uuid.New())
	remaining := []model.Entry{*createTestEntry(uuid.New()), *createTestEntry(uuid.New())}
	mock := &mockEntryRepo{entry: deleted, duplicates: remaining, filteredCount: len(remaining)}
	req := httptest.NewRequest(http.MethodDelete, "/api/entries/"+deleted.ID.String(), nil)
	rec := serveEntry(t, setupTestHandler(mock, false), req, http.StatusOK)

	if mock.deletedID != deleted.ID {
		t.Errorf("Delete(%s), want %s", mock.deletedID, deleted.ID)
	}
	if mock.listedURL != deleted.NormalizedURL {
		t.Errorf("ListByNormalizedURL(%q), want %q", mock.listedURL, deleted.NormalizedURL)
	}
	body := rec.Body.String()
	if got := strings.Count(body, `hx-swap-oob="outerHTML"`); got != len(remaining) {
		t.Fatalf("Delete() rendered %d OOB rows, want %d: %s", got, len(remaining), body)
	}
	for _, entry := range remaining {
		if !strings.Contains(body, `id="entry-`+entry.ID.String()+`"`) {
			t.Fatalf("Delete() body missing duplicate %s", entry.ID)
		}
	}
	if !strings.Contains(rec.Header().Get("HX-Trigger"), "Entry deleted") {
		t.Fatalf("HX-Trigger = %q", rec.Header().Get("HX-Trigger"))
	}
}

func TestDeleteRedirectsToCurrentDashboardPage(t *testing.T) {
	entry := createTestEntry(uuid.New())
	mock := &mockEntryRepo{entry: entry}
	req := httptest.NewRequest(http.MethodDelete, "/api/entries/"+entry.ID.String(), nil)
	req.Header.Set("HX-Current-URL", "https://learnd.test/?page=3")
	rec := serveEntry(t, setupTestHandler(mock, false), req, http.StatusOK)
	if got := rec.Header().Get("HX-Redirect"); got != "/?page=3" {
		t.Fatalf("HX-Redirect = %q, want /?page=3", got)
	}
}

func TestDeleteRepositoryError(t *testing.T) {
	entry := createTestEntry(uuid.New())
	mock := &mockEntryRepo{entry: entry, deleteErr: errors.New("db down")}
	req := httptest.NewRequest(http.MethodDelete, "/api/entries/"+entry.ID.String(), nil)
	serveEntry(t, setupTestHandler(mock, false), req, http.StatusInternalServerError)
}
