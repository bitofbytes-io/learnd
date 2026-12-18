package handler

import (
	"context"
	"errors"
	"html"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/repository"
	"github.com/drywaters/learnd/internal/ui"
	"github.com/drywaters/learnd/internal/ui/partials"
	"github.com/google/uuid"
)

func serveDashboard(t *testing.T, mock *mockEntryRepo, path string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	rec := httptest.NewRecorder()
	NewEntryHandler(mock, false, time.UTC).CapturePage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d: %s", path, rec.Code, rec.Body)
	}
	if len(mock.listCalls) != 1 {
		t.Fatalf("List() called %d times, want 1", len(mock.listCalls))
	}
	return rec
}

func TestCapturePageNavigation(t *testing.T) {
	for _, tt := range []struct {
		name       string
		headers    map[string]string
		fullPage   bool
		pushURL    string
		replaceURL string
	}{
		{name: "full page", fullPage: true},
		{
			name:    "entries region",
			headers: map[string]string{"HX-Request": "true", "HX-Target": "dashboard-entries-region"},
			pushURL: "/?page=2&q=go",
		},
		{
			name:       "automatic refresh",
			headers:    map[string]string{"HX-Request": "true", "HX-Target": "dashboard-entries-region", "HX-Trigger": "dashboard-entries-region"},
			replaceURL: "/?page=2&q=go",
		},
		{
			name:     "boosted navigation",
			headers:  map[string]string{"HX-Request": "true", "HX-Target": "dashboard-entries-region", "HX-Boosted": "true"},
			fullPage: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mock := &mockEntryRepo{
				filteredCount: 25,
				entries:       []model.Entry{*createTestEntry(uuid.New())},
			}
			rec := serveDashboard(t, mock, "/?page=2&q=go&tag=&type=", tt.headers)
			if got := rec.Header().Get("HX-Push-Url"); got != tt.pushURL {
				t.Errorf("HX-Push-Url = %q, want %q", got, tt.pushURL)
			}
			if got := rec.Header().Get("HX-Replace-Url"); got != tt.replaceURL {
				t.Errorf("HX-Replace-Url = %q, want %q", got, tt.replaceURL)
			}
			if mock.listTagsCalled != tt.fullPage {
				t.Errorf("ListTags() called = %t, want %t", mock.listTagsCalled, tt.fullPage)
			}
			body := rec.Body.String()
			for _, fragment := range []string{`id="dashboard-entries-region"`, "25 matching entries", "Test Entry"} {
				if !strings.Contains(body, fragment) {
					t.Errorf("missing %q", fragment)
				}
			}
			for _, fragment := range []string{"<html", "<main", `id="capture-form"`, `id="dashboard-filters"`} {
				if strings.Contains(body, fragment) != tt.fullPage {
					t.Errorf("expected %q present = %t", fragment, tt.fullPage)
				}
			}
		})
	}
}

func TestCapturePagePagination(t *testing.T) {
	for _, tt := range []struct {
		page          string
		total, offset int
		indicator     string
	}{
		{"nope", 0, 0, "Page 1 of 1"},
		{"2", 45, dashboardPageSize, "Page 2 of 3"},
		{"999", 21, dashboardPageSize, "Page 2 of 2"},
		{strconv.Itoa(math.MaxInt), 21, dashboardPageSize, "Page 2 of 2"},
	} {
		t.Run(tt.page, func(t *testing.T) {
			mock := &mockEntryRepo{filteredCount: tt.total}
			rec := serveDashboard(t, mock, "/?page="+tt.page, nil)
			if opts := mock.listCalls[0]; opts.Limit != dashboardPageSize || opts.Offset != tt.offset {
				t.Errorf("List() limit/offset = %d/%d, want %d/%d", opts.Limit, opts.Offset, dashboardPageSize, tt.offset)
			}
			if !strings.Contains(rec.Body.String(), tt.indicator) {
				t.Errorf("missing %q", tt.indicator)
			}
		})
	}
}

func TestCapturePageKeepsPrefillOutOfNavigation(t *testing.T) {
	mock := &mockEntryRepo{filteredCount: 45, entries: []model.Entry{*createTestEntry(uuid.New())}}
	rec := serveDashboard(t, mock, "/?page=2&text=Check+this+https://x.com/a", nil)
	body := rec.Body.String()
	if !regexp.MustCompile(`<a\b[^>]*\shref="/"[^>]*>\s*Previous\s*</a>`).MatchString(body) {
		t.Error(`missing Previous link with href="/"`)
	}
	for _, want := range []string{`value="https://x.com/a"`, `href="/?page=3"`, `return_to=%2F%3Fpage%3D2"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestSharedPrefillURL(t *testing.T) {
	tests := []struct {
		name  string
		query url.Values
		want  string
	}{
		{name: "url param", query: url.Values{"url": {"https://example.com/a"}}, want: "https://example.com/a"},
		{name: "url param wins over text", query: url.Values{"url": {"https://example.com/a"}, "text": {"see https://example.com/b"}}, want: "https://example.com/a"},
		{name: "link in text", query: url.Values{"text": {"Check this https://x.com/a"}}, want: "https://x.com/a"},
		{name: "link on its own line", query: url.Values{"title": {"A post"}, "text": {"A post\nhttps://x.com/a"}}, want: "https://x.com/a"},
		{name: "trailing punctuation trimmed", query: url.Values{"text": {"Read https://x.com/a."}}, want: "https://x.com/a"},
		{name: "parenthesized link", query: url.Values{"text": {"Read (https://x.com/a)."}}, want: "https://x.com/a"},
		{name: "angle-bracketed link", query: url.Values{"text": {"<https://x.com/a>"}}, want: "https://x.com/a"},
		{name: "quoted link", query: url.Values{"text": {"“https://x.com/a”"}}, want: "https://x.com/a"},
		{name: "balanced paren in link kept", query: url.Values{"text": {"See https://en.wikipedia.org/wiki/Go_(programming_language)"}}, want: "https://en.wikipedia.org/wiki/Go_(programming_language)"},
		{name: "wrapped link with inner paren", query: url.Values{"text": {"(https://en.wikipedia.org/wiki/Go_(programming_language))"}}, want: "https://en.wikipedia.org/wiki/Go_(programming_language)"},
		{name: "invalid url falls back to text", query: url.Values{"url": {"not a url"}, "text": {"https://x.com/a"}}, want: "https://x.com/a"},
		{name: "skips unsafe link in text", query: url.Values{"text": {"http://localhost/x then https://x.com/a"}}, want: "https://x.com/a"},
		{name: "text without link", query: url.Values{"text": {"just words"}}, want: ""},
		{name: "unsafe url dropped", query: url.Values{"url": {"http://127.0.0.1/admin"}}, want: ""},
		{name: "non-http scheme dropped", query: url.Values{"text": {"httpfoo:bar"}}, want: ""},
		{name: "empty", query: url.Values{}, want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sharedPrefillURL(tt.query); got != tt.want {
				t.Fatalf("sharedPrefillURL(%v) = %q, want %q", tt.query, got, tt.want)
			}
		})
	}
}

func TestCapturePageAppliesSearchAndFilters(t *testing.T) {
	entry := createTestEntry(uuid.New())
	mock := &mockEntryRepo{filteredCount: 45, entries: []model.Entry{*entry}}
	rec := serveDashboard(t, mock, "/?q=+go+%26+rust+&tag=go&type=youtube&page=2", nil)
	for name, opts := range map[string]repository.ListOptions{"List": mock.listCalls[0], "CountFiltered": mock.countOpts} {
		checkParsed(t, name, "query", opts.Query, new("go & rust"))
		checkParsed(t, name, "tag", opts.Tag, new("go"))
		checkParsed(t, name, "source type", opts.SourceType, new(model.SourceTypeYouTube))
	}
	if got := mock.listCalls[0].Offset; got != dashboardPageSize {
		t.Errorf("List() offset = %d, want %d", got, dashboardPageSize)
	}

	for _, want := range []string{
		`href="/?q=go+%26+rust&amp;tag=go&amp;type=youtube"`,
		`href="/?page=3&amp;q=go+%26+rust&amp;tag=go&amp;type=youtube"`,
		`href="/entries/` + entry.ID.String() + `/edit?return_to=` + url.QueryEscape("/?page=2&q=go+%26+rust&tag=go&type=youtube") + `"`,
	} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestCapturePageIgnoresInvalidFilters(t *testing.T) {
	mock := &mockEntryRepo{}
	serveDashboard(t, mock, "/?q=++&tag=&type=movie", nil)
	for name, opts := range map[string]repository.ListOptions{"List": mock.listCalls[0], "CountFiltered": mock.countOpts} {
		if opts.Query != nil || opts.Tag != nil || opts.SourceType != nil {
			t.Errorf("%s() options = %+v, want no filters", name, opts)
		}
	}
}

func TestCapturePageFailedFilter(t *testing.T) {
	mock := &mockEntryRepo{filteredCount: 1, failedCount: 3}
	rec := serveDashboard(t, mock, "/?status=failed&tag=go", nil)
	if !mock.listCalls[0].Failed || !mock.countOpts.Failed {
		t.Error("expected failed filter on List and CountFiltered")
	}
	for _, want := range []string{"1 matching entry", "3 entries failed to process", "retry-failed"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestCapturePageIgnoresFailedJobCountError(t *testing.T) {
	mock := &mockEntryRepo{failedCount: 1, failedCountErr: errors.New("database error")}
	rec := serveDashboard(t, mock, "/", nil)
	if strings.Contains(rec.Body.String(), "retry-failed") {
		t.Error("unexpected retry action after count error")
	}
}

func TestCapturePageKeepsUnknownTagButOnlySuggestsTagsInUse(t *testing.T) {
	mock := &mockEntryRepo{
		listTagsFn: func(context.Context) ([]string, error) { return []string{"ai", "go"}, nil },
	}
	rec := serveDashboard(t, mock, "/?tag=gone", nil)
	for _, want := range []string{
		`<option value="gone" selected>gone</option>`,
		`<datalist id="tag-suggestions"><option value="ai"></option><option value="go"></option></datalist>`,
	} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("missing %q", want)
		}
	}
}

// Stored tags may predate normalization, so the dashboard filter must accept
// whatever a report or entry-row link carries and match it exactly.
func TestStoredTagLinkRoundTripsThroughDashboardFilter(t *testing.T) {
	for _, stored := range []string{" go ", "Go", "c++", "two words"} {
		t.Run(stored, func(t *testing.T) {
			var report strings.Builder
			data := partials.ReportData{ByTag: []partials.TagReport{{Tag: stored, Count: 1, Time: 60}}}
			if err := partials.ReportResults(data).Render(context.Background(), &report); err != nil {
				t.Fatal(err)
			}
			m := regexp.MustCompile(`href="/\?([^"]*)"`).FindStringSubmatch(report.String())
			if m == nil {
				t.Fatalf("report has no tag link: %s", report.String())
			}
			link, err := url.ParseQuery(html.UnescapeString(m[1]))
			if err != nil {
				t.Fatal(err)
			}
			opts := dashboardListOptions(parseDashboardFilter(link))
			if opts.Tag == nil || *opts.Tag != stored {
				t.Fatalf("dashboard tag filter = %v, want %q", opts.Tag, stored)
			}
		})
	}
}

func TestDashboardPagePath(t *testing.T) {
	tests := []struct {
		name   string
		page   int
		filter ui.DashboardFilter
		want   string
	}{
		{name: "home", page: 1, want: "/"},
		{name: "page only", page: 2, want: "/?page=2"},
		{name: "filters on first page", page: 1, filter: ui.DashboardFilter{Query: "a b", Tag: "ai", SourceType: "doc"}, want: "/?q=a+b&tag=ai&type=doc"},
		{name: "failed with page", page: 2, filter: ui.DashboardFilter{Failed: true}, want: "/?page=2&status=failed"},
		{name: "filters with page", page: 3, filter: ui.DashboardFilter{Tag: "ai"}, want: "/?page=3&tag=ai"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := dashboardPagePath(tt.page, tt.filter); got != tt.want {
				t.Fatalf("dashboardPagePath() = %q, want %q", got, tt.want)
			}
		})
	}
}
