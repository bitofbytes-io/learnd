package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/drywaters/learnd/internal/repository"
	"github.com/google/uuid"
)

func TestEditPage(t *testing.T) {
	id := uuid.New()
	path := "/entries/" + id.String() + "/edit?return_to=%2F%3Fpage%3D2%26q%3Dgo%26tag%3Dai"
	tests := []struct {
		name    string
		tags    []string
		tagsErr error
		want    string
	}{
		{
			name: "tags listed",
			tags: []string{"ai", "test"},
			want: `list="tag-suggestions"><datalist id="tag-suggestions"><option value="ai"></option><option value="test"></option></datalist>`,
		},
		{
			name:    "tag list failure still renders the form",
			tagsErr: errors.New("database error"),
			want:    `list="tag-suggestions"><datalist id="tag-suggestions"></datalist>`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &mockEntryRepo{
				entry:      createTestEntry(id),
				listTagsFn: func(context.Context) ([]string, error) { return tt.tags, tt.tagsErr },
			}
			req := httptest.NewRequest(http.MethodGet, path, nil)
			rec := serveEntry(t, setupTestHandler(mock, false), req, http.StatusOK)
			if mock.getID != id {
				t.Errorf("GetByID(%s), want %s", mock.getID, id)
			}
			for _, want := range []string{
				tt.want,
				`href="/?page=2&amp;q=go&amp;tag=ai" hx-boost="false"`,
				`data-return-to="/?page=2&amp;q=go&amp;tag=ai"`,
				`evt.detail.elt === editForm && evt.detail.successful`,
			} {
				if !strings.Contains(rec.Body.String(), want) {
					t.Errorf("EditPage() body missing %q", want)
				}
			}
		})
	}
}

// Successful editor actions return a toast without re-rendering the row.
func checkEditToast(t *testing.T, mock *mockEntryRepo, rec *httptest.ResponseRecorder, toast string) {
	t.Helper()
	if rec.Body.Len() != 0 || mock.duplicateCountCalls != 0 {
		t.Errorf("expected no row rendering, got %d duplicate counts and body %q", mock.duplicateCountCalls, rec.Body.String())
	}
	if got := rec.Header().Get("HX-Trigger"); !strings.Contains(got, toast) {
		t.Errorf("HX-Trigger = %q, want %q", got, toast)
	}
}

func TestRefreshFromEditor(t *testing.T) {
	id := uuid.New()
	mock := &mockEntryRepo{entry: createTestEntry(id)}
	req := httptest.NewRequest(http.MethodPost, "/api/entries/"+id.String()+"/refresh-summary", nil)
	rec := serveEntry(t, setupTestHandler(mock, true), req, http.StatusOK)
	if mock.resetSummaryID != id {
		t.Errorf("ResetSummary(%s), want %s", mock.resetSummaryID, id)
	}
	checkEditToast(t, mock, rec, "Summary queued")

	req = httptest.NewRequest(http.MethodPost, "/api/entries/"+id.String()+"/refresh-enrichment", nil)
	req.Header.Set("HX-Trigger", "refetch-metadata")
	rec = serveEntry(t, setupTestHandler(mock, true), req, http.StatusOK)
	checkEditToast(t, mock, rec, "Enrichment queued")
}

func TestRejectUnavailableSummaries(t *testing.T) {
	id := uuid.New()
	mock := &mockEntryRepo{entry: createTestEntry(id)}
	req := httptest.NewRequest(http.MethodPost, "/api/entries/"+id.String()+"/refresh-summary", nil)
	serveEntry(t, setupTestHandler(mock, false), req, http.StatusUnprocessableEntity)
	if mock.resetSummaryID != uuid.Nil {
		t.Fatal("queued a summary without a provider")
	}
	for _, err := range []error{repository.ErrEnrichmentRequired, repository.ErrSummaryContentRequired} {
		mock.getErr = err
		rec := serveEntry(t, setupTestHandler(mock, true), req, http.StatusUnprocessableEntity)
		if rec.Header().Get("HX-Retarget") != "#summary-error" || !strings.Contains(rec.Body.String(), err.Error()) {
			t.Errorf("missing %q", err)
		}
	}
}
