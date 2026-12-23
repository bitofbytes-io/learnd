package summarizer

import (
	"net/http"
	"sync/atomic"
	"testing"
)

func TestClassifyVideos(t *testing.T) {
	g := newTestSummarizer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, `{"candidates":[{"content":{"parts":[{"text":"[{\"number\":2,\"tag\":\"tech\"},{\"number\":1,\"tag\":\"ai\"}]" }]}}]}`)
	})
	tags, err := g.ClassifyVideos(t.Context(), []Video{{Title: "LLMs"}, {Title: "Go"}})
	if err != nil || len(tags) != 2 || tags[0] != "ai" || tags[1] != "tech" {
		t.Fatalf("tags %v, error %v", tags, err)
	}
	for _, bad := range []string{`[]`, `[{"number":1,"tag":"ai"},{"number":1,"tag":"tech"}]`, `[{"number":1,"tag":"other"},{"number":2,"tag":"tech"}]`, `[{"number":0,"tag":"ai"},{"number":2,"tag":"tech"}]`} {
		if _, err := parseVideoTags(bad, 2); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestClassifyVideosNeverRetries(t *testing.T) {
	for _, status := range []int{429, 503} {
		var calls atomic.Int32
		g := newTestSummarizer(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			writeJSON(w, status, `{"error":{"message":"unavailable"}}`)
		})
		if _, err := g.ClassifyVideos(t.Context(), []Video{{Title: "Test"}}); err == nil || calls.Load() != 1 {
			t.Fatalf("status %d: %d calls, error %v", status, calls.Load(), err)
		}
	}
}
