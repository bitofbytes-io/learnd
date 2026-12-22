package server

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/drywaters/learnd/internal/config"
	"github.com/drywaters/learnd/internal/repository"
	"github.com/drywaters/learnd/internal/takeout"
	"github.com/drywaters/learnd/internal/testdb"
)

func TestYouTubeBackfillThroughRouter(t *testing.T) {
	pool := testdb.New(t)
	repo := repository.NewEntryRepository(pool)
	cfg := &config.Config{APIToken: testAPIToken, Location: time.UTC}
	router := New(cfg, repo, pool, false).Router()
	const route = "/imports/youtube/backfill"
	var revision string
	control := regexp.MustCompile(`name="revision" value="([^"]+)"`)
	check := func(method, path, action string, auth bool, status int, want ...string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader("action="+action))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		if auth {
			req.Header.Set("Authorization", "Bearer "+testAPIToken)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if parts := control.FindStringSubmatch(rec.Body.String()); len(parts) == 2 {
			revision = parts[1]
		}
		if rec.Code != status {
			t.Fatalf("got %d, want %d: %s", rec.Code, status, rec.Body.String())
		}
		for _, part := range want {
			if !strings.Contains(rec.Body.String(), part) {
				t.Fatalf("missing %q: %s", part, rec.Body.String())
			}
		}
		if status == 200 && rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("backfill page was cacheable")
		}
	}
	events := []takeout.Event{{URL: "https://www.youtube.com/watch?v=TestVideo_1", Title: "Synthetic", OccurredAt: time.Now()}}
	if _, err := repo.ImportYouTubeHistory(t.Context(), events, true); err != nil {
		t.Fatal(err)
	}
	check("GET", "/imports/youtube", "", true, 200, "Configure the YouTube API")
	check("POST", route, "start", true, 200, "Configure the YouTube API")
	cfg.YouTubeAPIKey = "test"
	router = New(cfg, repo, pool, false).Router()
	check("GET", route, "", true, 200, "Gemini is disabled", "YouTube lookup", `name="youtube" value="on"`)
	router = New(cfg, repo, pool, true).Router()
	check("POST", route, "start", false, 403)
	check("POST", route, "bogus", true, 400)
	check("GET", "/imports/youtube", "", true, 200, "Gemini receives", "API quota", `value="start"`)
	check("POST", route, "start&youtube=on", true, 422, "providers changed")
	check("GET", route, "", true, 200, `name="gemini" value="on"`, `value="start"`)
	check("POST", route, "start&youtube=on&gemini=on", true, 200, "0 of 1 entry processed", `value="pause"`, "every 15s")
	check("POST", route, "pause&revision="+revision, true, 200, "Paused", `value="resume"`)
	check("GET", route, "", true, 200, "Paused")
	stale := revision
	check("POST", route, "resume&revision="+revision, true, 200, "Running in the background")
	cfg.YouTubeAPIKey = ""
	router = New(cfg, repo, pool, true).Router()
	check("GET", route, "", true, 200, "Waiting for video details or a provider", "YouTube is disabled")
	router = New(cfg, repo, pool, false).Router()
	check("GET", route, "", true, 200, `value="pause"`)
	check("POST", route, "pause&revision="+revision, true, 200, "Paused")
	check("POST", route, "resume&revision="+stale, true, 200, "Paused")
}
