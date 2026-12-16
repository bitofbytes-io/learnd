package takeout

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestParseYouTubeHistory(t *testing.T) {
	t.Parallel()
	doc := `<!DOCTYPE html><html><head><title>My Activity</title></head><body>
<div class="outer-cell mdl-cell"><div class="mdl-grid">
<div class="header-cell">YouTube</div>
<div class="content-cell mdl-typography--body-1">
Watched&nbsp;<a href="https://www.youtube.com/watch?v=TestVideo_1&amp;t=123">One &amp; <span>two</span> &#x1F4DA;</a><br>
<a href="https://www.youtube.com/channel/UCexample">Synthetic channel</a><br />
Dec 16, 2026, 10:04:01&#x202F;AM EST</div>
<div class="content-cell"><b>Products:</b><br>YouTube</div>
</div></div>` +
		activity(`Watched <a href="https://youtu.be/TestVideo-2?feature=share">https://www.youtube.com/watch?v=TestVideo-2</a><br>Jul 5, 2026, 2:41:05 PM EST`) +
		activity(`Watched <a href="https://www.youtube.com/shorts/TestVideo-3">A short</a><br>7 Jan 2025, 08:59:02 GMT+05:30`) +
		activity(`Watched <a href="https://m.youtube.com/live/TestVideo-4">A livestream</a><br>November 2, 2026 3:04:05 AM UTC`) +
		activity(`Searched for <a href="https://www.youtube.com/results?search_query=synthetic">Synthetic result</a><br>Jul 5, 2026, 2:41:05 PM EST`) +
		activity(`Watched a video that has been removed<br><a href="https://www.youtube.com/watch?v=TestVideo_1">Not a link on the watch line</a><br>Jul 5, 2026, 2:41:05 PM EST`) +
		activity(`Watched <a href="https://www.youtube.com/channel/UCexample">Channel, not video</a><br>Jul 5, 2026, 2:41:05 PM EST`) +
		activity(`Watched <a href="https://youtu.be/TestVideo-4">Bad zone</a><br>Jul 5, 2026, 2:41:05 PM UNKNOWN`) +
		activity(`Watched <a href="https://youtu.be/TestVideo-4">No timestamp</a><br><a href="https://youtube.com/@example">Dec 16, 2026, 10:04:01 AM EST</a>`) +
		activity(`Tuned in to <a href="https://youtu.be/TestVideo-4">Other activity</a><br>Jul 5, 2026, 2:41:05 PM EST`) +
		`</body></html>`
	h, err := ParseYouTubeHistory(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	expected := []struct {
		id, title, at string
		offset        int
	}{
		{"TestVideo_1", "One & two 📚", "2026-12-16T15:04:01Z", -5 * 3600},
		{"TestVideo-2", "", "2026-07-05T19:41:05Z", -5 * 3600},
		{"TestVideo-3", "A short", "2025-01-07T03:29:02Z", 5*3600 + 30*60},
		{"TestVideo-4", "A livestream", "2026-11-02T03:04:05Z", 0},
	}
	if len(h.Events) != len(expected) {
		t.Fatalf("got %d events and issues %+v, want %d events", len(h.Events), h.Issues, len(expected))
	}
	for i, want := range expected {
		got := h.Events[i]
		_, offset := got.OccurredAt.Zone()
		if got.URL != "https://www.youtube.com/watch?v="+want.id ||
			got.Title != want.title || got.OccurredAt.UTC().Format(time.RFC3339) != want.at || offset != want.offset {
			t.Errorf("event %d = %+v, want %+v", i, got, want)
		}
	}
	reasons := []string{"Search activity", "no supported video link", "no supported video link", "unsupported format", "unsupported format", "not a recognized"}
	if len(h.Issues) != len(reasons) {
		t.Fatalf("issues = %+v, want %d", h.Issues, len(reasons))
	}
	for i, want := range reasons {
		issue := h.Issues[i]
		wantRow := len(expected) + i + 1
		if issue.Row != wantRow || !strings.Contains(issue.Reason, want) || strings.Contains(issue.Reason, "Synthetic") {
			t.Errorf("issue = %+v, want row %d and reason containing %q", issue, wantRow, want)
		}
	}
}

func activity(content string) string {
	return `<div class="outer-cell extra"><div><div class="content-cell extra">` + content + `</div></div></div>`
}

func TestParseYouTubeHistoryReportsAnAllSkippedExport(t *testing.T) {
	t.Parallel()
	h, err := ParseYouTubeHistory(strings.NewReader(activity(`Searched for <a href="/results">Synthetic result</a>`)))
	if err != nil || len(h.Events) != 0 || len(h.Issues) != 1 {
		t.Fatalf("got %+v, %v; want an unmappable row", h, err)
	}
}

func TestParseYouTubeHistoryRejectsMalformedOrOversizedInput(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, want string
		input      io.Reader
	}{
		{"empty", "not a recognized", strings.NewReader("")},
		{"plain text", "not a recognized", strings.NewReader("Watched https://youtu.be/TestVideo_1")},
		{"unrelated HTML", "not a recognized", strings.NewReader(`<html><div class="content-cell">Watched</div></html>`)},
		{"inert template", "not a recognized", strings.NewReader(`<template>` + activity("Watched") + `</template>`)},
		{"truncated row", "ends inside", strings.NewReader(activity("Watched") + `<div class="outer-cell">`)},
		{"record cap", "50,000-row limit", strings.NewReader(strings.Repeat(activity("Watched"), maxHistoryRows+1))},
		{"token cap", "buffer exceeded", bytes.NewReader(bytes.Repeat([]byte("x"), maxHTMLToken+1))},
		{"read error", "synthetic read error", io.MultiReader(strings.NewReader(activity("Watched")), failedReader{})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, err := ParseYouTubeHistory(tt.input)
			if err == nil || !strings.Contains(err.Error(), tt.want) || len(h.Events)+len(h.Issues) > 0 {
				t.Fatalf("got %+v, %v; want empty history and error containing %q", h, err, tt.want)
			}
		})
	}
}

type failedReader struct{}

func (failedReader) Read([]byte) (int, error) { return 0, errors.New("synthetic read error") }

func TestCanonicalYouTubeURL(t *testing.T) {
	t.Parallel()
	const id = "TestVideo_1"
	const want = "https://www.youtube.com/watch?v=" + id
	for _, candidate := range []string{
		want,
		"http://www.YouTube.com/watch?feature=share&v=" + id + "&t=135#ignore",
		"https://youtube.com/watch?v=" + id,
		"https://m.youtube.com/watch?v=" + id,
		"https://music.youtube.com/watch?v=" + id,
		"https://youtu.be/" + id,
		"https://www.youtube.com/shorts/" + id + "?feature=share",
		"https://www.youtube.com/live/" + id,
	} {
		if got, ok := CanonicalYouTubeURL(candidate); !ok || got != want {
			t.Errorf("CanonicalYouTubeURL(%q) = %q, %t; want %q, true", candidate, got, ok, want)
		}
	}
	for _, candidate := range []string{
		"https://www.youtube.com.example.com/watch?v=" + id,
		"https://www-youtube.com/watch?v=" + id,
		"https://youtu.be.example.com/" + id,
		"https://example.com@www.youtube.com/watch?v=" + id,
		"https://www.youtube.com:8443/watch?v=" + id,
		"file://www.youtube.com/watch?v=" + id,
		"//youtu.be/" + id,
		"https://www.youtube.com/watch?v=" + id + "&v=TestVideo_2",
		"https://www.youtube.com/channel/" + id,
		"https://www.youtube.com/results?v=" + id,
		"https://www.youtube.com/shorts/" + id + "/comments",
		"https://www.youtube.com/%2Fshorts/" + id,
		"https://youtu.be/" + id + "extra",
		"https://youtu.be/short",
		"https://youtu.be/TestVideo!1",
	} {
		if got, ok := CanonicalYouTubeURL(candidate); ok || got != "" {
			t.Errorf("CanonicalYouTubeURL(%q) = %q, %t; want empty, false", candidate, got, ok)
		}
	}
}
