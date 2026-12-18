package handler

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/drywaters/learnd/internal/model"
	"github.com/google/uuid"
)

func TestEntrySourceLink(t *testing.T) {
	h := &EntryHandler{}
	for raw, want := range map[string]string{
		"https://Example.com/path":            "https://example.com/path",
		"https://[2001:4860:4860::8888]/path": "https://[2001:4860:4860::8888]/path",
		"javascript:alert(1)":                 "",
	} {
		if view := h.entryView(&model.Entry{SourceURL: raw}); view.SourceHref != want {
			t.Errorf("source link for %q = %q, want %q", raw, view.SourceHref, want)
		}
	}
}

func TestCreateRejectsUnsafeSourceURL(t *testing.T) {
	mock := &mockEntryRepo{}
	req := entryFormRequest(http.MethodPost, "/api/entries", url.Values{"url": {"http://127.0.0.1/private"}})
	serveEntry(t, setupTestHandler(mock, false), req, http.StatusUnprocessableEntity)
	if mock.createInput != nil {
		t.Fatal("Create should not be called for unsafe URL")
	}
}

func TestCreateStoresValidatedSourceURL(t *testing.T) {
	mock := &mockEntryRepo{entry: createTestEntry(uuid.New())}
	form := url.Values{"url": {"https://Example.com/path/?utm_source=x#section"}}
	req := entryFormRequest(http.MethodPost, "/api/entries", form)
	req.Header.Set("HX-Current-URL", "https://learnd.test/?page=2")
	rec := serveEntry(t, setupTestHandler(mock, false), req, http.StatusOK)
	if got := rec.Header().Get("HX-Redirect"); got != "/" {
		t.Errorf("HX-Redirect = %q, want /", got)
	}

	gotInput := mock.createInput
	if gotInput == nil {
		t.Fatal("Create was not called")
	}
	if gotInput.SourceURL != "https://example.com/path/?utm_source=x#section" {
		t.Fatalf("SourceURL = %q", gotInput.SourceURL)
	}
	if gotInput.NormalizedURL != "https://example.com/path" {
		t.Fatalf("NormalizedURL = %q", gotInput.NormalizedURL)
	}
}

func TestCreateRerendersExistingDuplicates(t *testing.T) {
	created := createTestEntry(uuid.New())
	older := createTestEntry(uuid.New())
	mock := &mockEntryRepo{entry: created, duplicates: []model.Entry{*created, *older}}
	form := url.Values{"url": {created.SourceURL}, "allow_duplicate": {"1"}}
	req := entryFormRequest(http.MethodPost, "/api/entries", form)
	rec := serveEntry(t, setupTestHandler(mock, false), req, http.StatusOK)

	body := rec.Body.String()
	if mock.duplicateCountCalls != 1 {
		t.Errorf("duplicate count calls = %d, want one for the whole response", mock.duplicateCountCalls)
	}
	newRow := strings.Index(body, `id="entry-`+created.ID.String()+`"`)
	oldRow := strings.Index(body, `id="entry-`+older.ID.String()+`"`)
	if newRow < 0 || oldRow < newRow {
		t.Fatalf("Create() body should render the new row, then the duplicate: %s", body)
	}
	if got := strings.Count(body, "Duplicate x2"); got != 2 {
		t.Errorf("Create() rendered %d duplicate badges, want both rows marked", got)
	}
	if got := strings.Count(body, `hx-swap-oob="outerHTML"`); got != 1 {
		t.Fatalf("Create() rendered %d OOB rows, want 1 (the older duplicate)", got)
	}
}

func TestCreateBoundsDuplicateRows(t *testing.T) {
	entry := createTestEntry(uuid.New())
	mock := &mockEntryRepo{entry: entry}
	for range dashboardPageSize + 1 {
		mock.duplicates = append(mock.duplicates, *createTestEntry(uuid.New()))
	}
	req := entryFormRequest(http.MethodPost, "/api/entries", url.Values{"url": {entry.SourceURL}, "allow_duplicate": {"1"}})
	body := serveEntry(t, setupTestHandler(mock, false), req, http.StatusOK).Body.String()
	if got := strings.Count(body, `hx-swap-oob="outerHTML"`); got != dashboardPageSize || !strings.Contains(body, "Duplicate x21") {
		t.Fatalf("rendered %d rows, want one page with the full count", got)
	}
}
