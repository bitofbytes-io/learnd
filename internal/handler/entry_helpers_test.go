package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/repository"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type mockEntryRepo struct {
	entry      *model.Entry
	entries    []model.Entry
	getErr     error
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
	resetSummaryID      uuid.UUID
	duplicateCountCalls int
	listedURL           string
	includeSummaries    bool

	// Dashboard tests also use this fake to inspect filters and pagination.
	filteredCount   int
	listCalls       []repository.ListOptions
	countOpts       repository.ListOptions
	listTagsCalled  bool
	countFilteredFn func(context.Context, repository.ListOptions) (int, error)
	listTagsFn      func(context.Context) ([]string, error)
	failedCount     int
	failedCountErr  error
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
	return m.entry, m.getErr
}

func (m *mockEntryRepo) entryError() error {
	if m.entry == nil && m.getErr == nil {
		return repository.ErrEntryNotFound
	}
	return m.getErr
}

func (m *mockEntryRepo) Delete(_ context.Context, id uuid.UUID) (string, error) {
	m.deletedID = id
	if err := m.entryError(); err != nil {
		return "", err
	}
	return m.entry.NormalizedURL, nil
}

func (m *mockEntryRepo) List(_ context.Context, opts repository.ListOptions) ([]model.Entry, error) {
	m.listCalls = append(m.listCalls, opts)
	if opts.NormalizedURL != "" {
		m.listedURL = opts.NormalizedURL
		return m.duplicates[:min(len(m.duplicates), opts.Limit)], nil
	}
	return m.entries, nil
}

func (m *mockEntryRepo) CountFiltered(ctx context.Context, opts repository.ListOptions) (int, error) {
	if opts == (repository.ListOptions{Failed: true}) || opts.FailedEnrichmentOnly {
		return m.failedCount, m.failedCountErr
	}
	m.countOpts = opts
	if m.countFilteredFn != nil {
		return m.countFilteredFn(ctx, opts)
	}
	return m.filteredCount, nil
}

func (m *mockEntryRepo) ListTags(ctx context.Context) ([]string, error) {
	m.listTagsCalled = true
	if m.listTagsFn != nil {
		return m.listTagsFn(ctx)
	}
	return nil, nil
}

func (m *mockEntryRepo) GetLatestByNormalizedURL(context.Context, string) (*repository.DuplicateEntry, error) {
	return nil, nil
}

func (m *mockEntryRepo) GetDuplicateCountsByNormalizedURL(_ context.Context, normalizedURLs []string) (map[string]int, error) {
	m.duplicateCountCalls++
	counts := make(map[string]int)
	for _, entry := range m.duplicates {
		if slices.Contains(normalizedURLs, entry.NormalizedURL) {
			counts[entry.NormalizedURL]++
		}
	}
	return counts, nil
}

func (m *mockEntryRepo) ResetEnrichment(_ context.Context, id uuid.UUID) (*model.Entry, error) {
	m.resetEnrichmentID = id
	return m.entry, m.entryError()
}

func (m *mockEntryRepo) ResetSummary(_ context.Context, id uuid.UUID) error {
	m.resetSummaryID = id
	return m.entryError()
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
		Tag:              new("test"),
		SourceType:       model.SourceTypeArticle,
		Title:            new("Test Entry"),
		Description:      new("Test Description"),
		SummaryText:      new("Test Summary"),
		EnrichmentStatus: model.StatusOK,
		SummaryStatus:    model.StatusOK,
	}
}

func setupTestHandler(repo EntryRepo, summaryEnabled bool) *chi.Mux {
	handler := NewEntryHandler(repo, summaryEnabled, time.UTC)
	r := chi.NewRouter()
	handler.RegisterRoutes(r)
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
