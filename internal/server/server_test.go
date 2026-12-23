package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/drywaters/learnd/internal/config"
	"github.com/drywaters/learnd/internal/handler"
	"github.com/drywaters/learnd/internal/middleware"
	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/repository"
	"github.com/drywaters/learnd/internal/testdb"
)

const testAPIToken = "test-api-token"

func newTestRouter(t *testing.T) (http.Handler, *repository.EntryRepository) {
	t.Helper()
	pool := testdb.New(t)
	repo := repository.NewEntryRepository(pool)
	cfg := &config.Config{APIToken: testAPIToken, SecureCookies: true, Location: time.UTC}
	return New(cfg, repo, pool, false).Router(), repo
}

// Probes run without credentials, so /health and /ready must stay outside
// the auth group. An unreachable database turns /ready into a 503 while
// /health keeps reporting that the process is up.
func TestProbesBypassAuth(t *testing.T) {
	down := pingerFunc(func(context.Context) error { return errors.New("unreachable") })
	cfg := &config.Config{APIToken: testAPIToken, SecureCookies: true, Location: time.UTC}
	tests := []struct {
		name     string
		db       handler.Pinger
		path     string
		wantCode int
		wantBody string
	}{
		{"health", down, "/health", http.StatusOK, "ok"},
		{"ready ok", pingerFunc(func(context.Context) error { return nil }), "/ready", http.StatusOK, `{"status":"ok","db":"ok"}`},
		{"ready unreachable db", down, "/ready", http.StatusServiceUnavailable, `{"status":"degraded","db":"error"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			router := New(cfg, nil, tt.db, false).Router()
			rec := httptest.NewRecorder()

			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))

			if rec.Code != tt.wantCode {
				t.Fatalf("GET %s status = %d, want %d: %s", tt.path, rec.Code, tt.wantCode, rec.Body.String())
			}
			if got := strings.TrimSpace(rec.Body.String()); got != tt.wantBody {
				t.Fatalf("GET %s body = %q, want %q", tt.path, got, tt.wantBody)
			}
		})
	}
}

type pingerFunc func(context.Context) error

func (f pingerFunc) Ping(ctx context.Context) error { return f(ctx) }

// The iOS Shortcut posts a form to /api/entries with a Bearer token and no
// Origin header. This guards that path through the real router and auth
// middleware.
func TestBearerTokenCanCreateEntry(t *testing.T) {
	router, repo := newTestRouter(t)

	form := url.Values{"url": {"https://example.com/shortcut-article"}}
	req := httptest.NewRequest(http.MethodPost, "/api/entries", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+testAPIToken)
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/entries status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if got := rec.Header().Get("X-Entry-Created"); got != "true" {
		t.Fatalf("X-Entry-Created = %q, want %q", got, "true")
	}
	count, err := repo.CountFiltered(context.Background(), repository.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("entry count = %d, want 1", count)
	}
}

func TestDuplicateCaptureRequiresConfirmation(t *testing.T) {
	router, repo := newTestRouter(t)
	const source = "https://example.test/article"
	if _, err := repo.Create(t.Context(), &model.CreateEntryInput{SourceURL: source, NormalizedURL: source}); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"url": {source + "?utm_source=test"}}
	post := func() *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/entries", strings.NewReader(form.Encode()))
		req.Header.Set("Authorization", "Bearer "+testAPIToken)
		req.Header.Set("HX-Current-URL", "https://learnd.test/")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("capture status %d: %s", rec.Code, rec.Body.String())
		}
		return rec
	}
	if rec := post(); rec.Header().Get("HX-Redirect") != "" || !strings.Contains(rec.Body.String(), `name="allow_duplicate" value="1"`) {
		t.Fatalf("missing duplicate confirmation: %s", rec.Body.String())
	}
	if n, err := repo.CountFiltered(t.Context(), repository.ListOptions{}); err != nil || n != 1 {
		t.Fatalf("before confirmation: count=%d err=%v", n, err)
	}
	form.Set("allow_duplicate", "1")
	if got := post().Header().Get("HX-Redirect"); got != "/" {
		t.Fatalf("after confirmation: HX-Redirect = %q", got)
	}
	if n, err := repo.CountFiltered(t.Context(), repository.ListOptions{}); err != nil || n != 2 {
		t.Fatalf("after confirmation: count=%d err=%v", n, err)
	}
}

func TestEntryJSONReadRoutesAreRemoved(t *testing.T) {
	router := New(&config.Config{APIToken: testAPIToken, Location: time.UTC}, nil, nil, false).Router()

	for _, path := range []string{"/api/entries", "/api/entries/00000000-0000-0000-0000-000000000000"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+testAPIToken)
		rec := httptest.NewRecorder()

		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET %s status = %d, want %d", path, rec.Code, http.StatusMethodNotAllowed)
		}
	}
}

// LRN-7: a PUT that omits fields used to write NULL into them, and a NULL
// source_type failed with a 500.
func TestUpdateLeavesOmittedFieldsUnchanged(t *testing.T) {
	router, repo := newTestRouter(t)
	ctx := context.Background()
	tag, notes, title := "go", "first notes", "Original title"
	created, err := repo.Create(ctx, &model.CreateEntryInput{
		SourceURL: "https://example.com/put", NormalizedURL: "https://example.com/put", Tag: &tag, Notes: &notes,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Update(ctx, created.ID, &model.UpdateEntryInput{Title: model.Some(&title)}); err != nil {
		t.Fatal(err)
	}

	put := func(form url.Values) *model.Entry {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/api/entries/"+created.ID.String(), strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", "Bearer "+testAPIToken)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT %v status = %d: %s", form, rec.Code, rec.Body.String())
		}
		entry, err := repo.GetByID(ctx, created.ID)
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}

	entry := put(url.Values{"quantity": {"3"}})
	if entry.Quantity == nil || *entry.Quantity != 3 {
		t.Fatalf("quantity = %v, want 3", entry.Quantity)
	}
	if entry.Tag == nil || *entry.Tag != tag || entry.Notes == nil || *entry.Notes != notes ||
		entry.Title == nil || *entry.Title != title || entry.SourceType != model.SourceTypeOther {
		t.Fatalf("omitted fields changed: tag=%v notes=%v title=%v type=%s", entry.Tag, entry.Notes, entry.Title, entry.SourceType)
	}

	entry = put(url.Values{"title": {""}, "source_type": {""}})
	if entry.Title != nil {
		t.Fatalf("title = %q, want cleared", *entry.Title)
	}
	if entry.SourceType != model.SourceTypeOther || entry.Quantity == nil || *entry.Quantity != 3 {
		t.Fatalf("type=%s quantity=%v, want unchanged", entry.SourceType, entry.Quantity)
	}
}

func TestAuthPostsBehindProxy(t *testing.T) {
	cfg := &config.Config{APIToken: testAPIToken, SecureCookies: true, Location: time.UTC}
	router := New(cfg, nil, nil, false).Router()
	const origin = "https://learnd.example"
	tests := []struct {
		name, origin, site string
		status             int
	}{
		{"same origin", origin, "same-origin", http.StatusSeeOther},
		{"matching origin without fetch metadata", origin, "", http.StatusSeeOther},
		{"foreign origin", "https://other.example", "", http.StatusForbidden},
		{"cross-site without origin", "", "cross-site", http.StatusForbidden},
		{"cross-site with matching host", "http://learnd.example", "cross-site", http.StatusForbidden},
		{"same-site but different origin", "https://sub.learnd.example", "same-site", http.StatusForbidden},
		{"non-browser client", "", "", http.StatusSeeOther},
	}
	for _, path := range []string{"/login", "/logout"} {
		for _, tt := range tests {
			t.Run("POST "+path+"/"+tt.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, "http://learnd.example"+path, strings.NewReader("api_key="+testAPIToken))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				req.Header.Set("X-Forwarded-Proto", "https")
				if tt.origin != "" {
					req.Header.Set("Origin", tt.origin)
				}
				if tt.site != "" {
					req.Header.Set("Sec-Fetch-Site", tt.site)
				}
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if rec.Code != tt.status {
					t.Fatalf("status = %d, want %d", rec.Code, tt.status)
				}
				cookies := rec.Result().Cookies()
				if tt.status == http.StatusForbidden {
					if len(cookies) != 0 || rec.Body.String() != "Forbidden\n" {
						t.Error("expected a plain 403 without a session change")
					}
					return
				}
				if len(cookies) != 1 || cookies[0].Name != middleware.SessionCookieName {
					t.Fatal("expected a session cookie")
				}
				if expired := cookies[0].MaxAge < 0; expired != (path == "/logout") {
					t.Errorf("session cookie expired = %t for %s", expired, path)
				}
			})
		}
	}
}

func TestPublicRouterSecurityHeaders(t *testing.T) {
	cfg := &config.Config{APIToken: testAPIToken, SecureCookies: true, Location: time.UTC}
	router := New(cfg, nil, pingerFunc(func(context.Context) error {
		return errors.New("database unavailable")
	}), false).Router()
	tests := []struct {
		name   string
		method string
		path   string
		origin string
		token  string
		status int
	}{
		{"health", http.MethodGet, "/health", "", "", http.StatusOK},
		{"login", http.MethodGet, "/login", "", "", http.StatusOK},
		{"protected redirect", http.MethodGet, "/", "", "", http.StatusSeeOther},
		{"login redirect", http.MethodPost, "/login", "http://example.com", "", http.StatusSeeOther},
		{"not found", http.MethodGet, "/does-not-exist", "", "", http.StatusNotFound},
		{"database error", http.MethodGet, "/ready", "", "", http.StatusServiceUnavailable},
		{"protected page", http.MethodGet, "/reports", "", testAPIToken, http.StatusOK},
		{"invalid bearer", http.MethodGet, "/", "", "wrong-token", http.StatusUnauthorized},
		{"cross-origin login", http.MethodPost, "/login", "https://other.example", "", http.StatusForbidden},
		{"protected bad input", http.MethodGet, "/entries/not-a-uuid/edit", "", testAPIToken, http.StatusBadRequest},
		{"recovered panic", http.MethodGet, "/", "", testAPIToken, http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var body string
			if tt.method == http.MethodPost {
				body = "api_key=" + testAPIToken
			}
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(body))
			if tt.origin != "" {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				req.Header.Set("Origin", tt.origin)
			}
			if tt.token != "" {
				req.Header.Set("Authorization", "Bearer "+tt.token)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tt.status, rec.Body.String())
			}
			for name, want := range map[string]string{
				"X-Content-Type-Options": "nosniff",
				"Referrer-Policy":        "same-origin",
				"X-Frame-Options":        "DENY",
				"Content-Security-Policy": "default-src 'self'; " +
					"script-src 'self' 'unsafe-inline' 'unsafe-eval'; " +
					"style-src 'self' 'unsafe-inline' https://fonts.googleapis.com; " +
					"font-src 'self' https://fonts.gstatic.com; " +
					"img-src 'self' data:; connect-src 'self'; " +
					"object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'",
			} {
				if got := rec.Header().Get(name); got != want {
					t.Errorf("%s = %q, want %q", name, got, want)
				}
			}
		})
	}
}
