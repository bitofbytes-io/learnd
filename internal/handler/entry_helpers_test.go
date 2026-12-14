package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/repository"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func intPtr(v int) *int                                  { return &v }
func strPtr(v string) *string                            { return &v }
func sourceTypePtr(v model.SourceType) *model.SourceType { return &v }

type mockEntryRepo struct {
	entry      *model.Entry
	getErr     error
	updateErr  error
	deleteErr  error
	count      int
	duplicates []model.Entry
	requeued   repository.FailedJobs
	retryErr   error

	// Recorded arguments and calls.
	createInput         *model.CreateEntryInput
	updateInput         *model.UpdateEntryInput
	getID               uuid.UUID
	updateID            uuid.UUID
	deletedID           uuid.UUID
	resetEnrichmentID   uuid.UUID
	duplicateCountCalls int
	listedURL           string
	includeSummaries    bool

	// Dashboard tests also use this fake to inspect filters and pagination.
	listFn                            func(context.Context, repository.ListOptions) ([]model.Entry, error)
	countFilteredFn                   func(context.Context, repository.ListOptions) (int, error)
	listTagsFn                        func(context.Context) ([]string, error)
	getDuplicateCountsByNormalizedURL func(context.Context, []string) (map[string]int, error)
	countFailedJobsFn                 func(context.Context) (repository.FailedJobs, error)
}

func (m *mockEntryRepo) GetByID(_ context.Context, id uuid.UUID) (*model.Entry, error) {
	m.getID = id
	return m.entry, m.getErr
}

func (m *mockEntryRepo) Create(_ context.Context, input *model.CreateEntryInput) (*model.Entry, error) {
	m.createInput = input
	return m.entry, nil
}

func (m *mockEntryRepo) Update(_ context.Context, id uuid.UUID, input *model.UpdateEntryInput) (*model.Entry, error) {
	m.updateID, m.updateInput = id, input
	return m.entry, m.updateErr
}

func (m *mockEntryRepo) Delete(_ context.Context, id uuid.UUID) error {
	m.deletedID = id
	return m.deleteErr
}

func (m *mockEntryRepo) List(ctx context.Context, opts repository.ListOptions) ([]model.Entry, error) {
	if m.listFn != nil {
		return m.listFn(ctx, opts)
	}
	return nil, nil
}

func (m *mockEntryRepo) Count(context.Context) (int, error) {
	return m.count, nil
}

func (m *mockEntryRepo) CountFiltered(ctx context.Context, opts repository.ListOptions) (int, error) {
	if m.countFilteredFn != nil {
		return m.countFilteredFn(ctx, opts)
	}
	return 0, nil
}

func (m *mockEntryRepo) ListTags(ctx context.Context) ([]string, error) {
	if m.listTagsFn != nil {
		return m.listTagsFn(ctx)
	}
	return nil, nil
}

func (m *mockEntryRepo) GetLatestByNormalizedURL(context.Context, string) (*repository.DuplicateEntry, error) {
	return nil, nil
}

func (m *mockEntryRepo) CountByNormalizedURL(context.Context, string) (int, error) {
	m.duplicateCountCalls++
	return max(1, len(m.duplicates)), nil
}

func (m *mockEntryRepo) GetDuplicateCountsByNormalizedURL(ctx context.Context, urls []string) (map[string]int, error) {
	if m.getDuplicateCountsByNormalizedURL != nil {
		return m.getDuplicateCountsByNormalizedURL(ctx, urls)
	}
	return nil, nil
}

func (m *mockEntryRepo) ListByNormalizedURL(_ context.Context, normalizedURL string) ([]model.Entry, error) {
	m.listedURL = normalizedURL
	return m.duplicates, nil
}

func (m *mockEntryRepo) ResetEnrichment(_ context.Context, id uuid.UUID) error {
	m.resetEnrichmentID = id
	return nil
}

func (m *mockEntryRepo) ResetSummary(context.Context, uuid.UUID) error {
	return nil
}

func (m *mockEntryRepo) CountFailedJobs(ctx context.Context) (repository.FailedJobs, error) {
	if m.countFailedJobsFn != nil {
		return m.countFailedJobsFn(ctx)
	}
	return repository.FailedJobs{}, nil
}

func (m *mockEntryRepo) RetryFailedJobs(_ context.Context, includeSummaries bool) (repository.FailedJobs, error) {
	m.includeSummaries = includeSummaries
	return m.requeued, m.retryErr
}

func createTestEntry(id uuid.UUID) *model.Entry {
	return &model.Entry{
		ID:               id,
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
		SourceURL:        "https://example.com/test/",
		NormalizedURL:    "https://example.com/test",
		Tag:              strPtr("test"),
		SourceType:       model.SourceTypeArticle,
		Title:            strPtr("Test Entry"),
		Description:      strPtr("Test Description"),
		SummaryText:      strPtr("Test Summary"),
		EnrichmentStatus: model.StatusOK,
		SummaryStatus:    model.StatusOK,
	}
}

func setupTestHandler(repo EntryRepo, summaryEnabled bool) *chi.Mux {
	handler := NewEntryHandler(repo, summaryEnabled)
	r := chi.NewRouter()
	r.Post("/api/entries", handler.Create)
	r.Put("/api/entries/{id}", handler.Update)
	r.Delete("/api/entries/{id}", handler.Delete)
	r.Post("/api/entries/retry-failed", handler.RetryFailed)
	r.Post("/api/entries/{id}/refresh-enrichment", handler.RefreshEnrichment)
	r.Post("/api/entries/{id}/refresh-summary", handler.RefreshSummary)
	r.Get("/entries/{id}/status", handler.Status)
	r.Get("/entries/{id}/edit", handler.EditPage)
	return r
}

func entryFormRequest(method, path string, form url.Values) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return req
}

func serveEntry(t *testing.T, router http.Handler, req *http.Request, wantStatus int) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		t.Fatalf("%s %s status = %d, want %d: %s", req.Method, req.URL, rec.Code, wantStatus, rec.Body.String())
	}
	return rec
}
