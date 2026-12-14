package pages

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/ui"
	"github.com/google/uuid"
)

func TestEditPage(t *testing.T) {
	id := uuid.MustParse("550e8400-e29b-41d4-a716-446655440000")
	str := func(s string) *string { return &s }
	num := func(n int) *int { return &n }

	full := ui.EntryView{
		Entry: model.Entry{
			ID:               id,
			CreatedAt:        time.Date(2025, time.March, 4, 10, 0, 0, 0, time.UTC),
			SourceURL:        "https://example.test/articles/go",
			Domain:           str("example.test"),
			Tag:              str("go-lang"),
			TimeSpentSeconds: num(1800),
			Quantity:         num(12),
			Notes:            str("read twice"),
			Title:            str("Go Tips"),
			Description:      str("A short intro"),
			SummaryText:      str("Summary body"),
			SourceType:       model.SourceTypePodcast,
		},
		SourceHref:    "https://example.test/articles/go",
		HasSourceHref: true,
	}
	bare := ui.EntryView{Entry: model.Entry{
		ID:         id,
		SourceURL:  "not a link",
		SourceType: model.SourceTypeOther,
	}}
	long := ui.EntryView{Entry: model.Entry{
		ID:         id,
		SourceURL:  "https://example.test/" + strings.Repeat("a", 60),
		SourceType: model.SourceTypeArticle,
	}}

	tests := []struct {
		name     string
		entry    ui.EntryView
		returnTo string
		tags     []string
		want     []string
		absent   []string
	}{
		{
			name:     "fully populated entry",
			entry:    full,
			returnTo: "/?page=2",
			tags:     []string{"ai", "go-lang"},
			want: []string{
				"<title>Edit Entry - learnd</title>",
				`hx-put="/api/entries/` + id.String() + `"`,
				`data-return-to="/?page=2"`,
				`hx-post="/api/entries/` + id.String() + `/refresh-enrichment"`,
				`hx-post="/api/entries/` + id.String() + `/refresh-summary"`,
				`<a href="https://example.test/articles/go" target="_blank" rel="noopener noreferrer"`,
				"Mar 4, 2025",
				"example.test</span>",
				`id="tag" name="tag" value="go-lang"`,
				`list="tag-suggestions"`,
				`<option value="ai"></option>`,
				`id="time_spent" name="time_spent" value="30"`,
				`id="quantity" name="quantity" value="12"`,
				`>read twice</textarea>`,
				`id="title" name="title" value="Go Tips"`,
				`id="description" name="description" value="A short intro"`,
				`>Summary body</textarea>`,
				`<option value="podcast" selected>Podcast</option>`,
				`<a href="/?page=2" hx-boost="false"`,
				"Save Changes",
				"Re-fetch",
				"Re-summarize",
			},
			absent: []string{`<option value="youtube" selected`, `<option value="other" selected`},
		},
		{
			name:     "entry without optional fields",
			entry:    bare,
			returnTo: "/",
			want: []string{
				`data-return-to="/"`,
				`id="tag" name="tag" value=""`,
				`id="time_spent" name="time_spent" value=""`,
				`id="quantity" name="quantity" value=""`,
				`id="title" name="title" value=""`,
				`<option value="other" selected>Other</option>`,
				"not a link</span>",
				`<datalist id="tag-suggestions"></datalist>`,
			},
			absent: []string{"target=\"_blank\"", ">Domain<"},
		},
		{
			name:     "long source URL is truncated",
			entry:    long,
			returnTo: "/",
			want:     []string{"https://example.test/" + strings.Repeat("a", 26) + "...", `<option value="article" selected>Article</option>`},
			absent:   []string{strings.Repeat("a", 40)},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertRendered(t, renderPage(t, EditPage(tt.entry, tt.returnTo, tt.tags)), tt.want, tt.absent)
		})
	}
}

func TestEditPageSummaryRequest(t *testing.T) {
	if _, err := exec.LookPath("google-chrome"); err != nil {
		if os.Getenv("GITHUB_ACTIONS") == "true" {
			t.Fatal(err)
		}
		t.Skip("install google-chrome to test edit form submissions")
	}

	const original = "First line\nSecond line"
	tests := []struct {
		name    string
		initial string
		edits   []string
		want    []string // nil means omitted, an empty string means explicitly cleared.
	}{
		{"unchanged empty", "", []string{}, nil},
		{"unchanged", original, []string{}, nil},
		{"reverted", original, []string{"draft", original}, nil},
		{"cleared", original, []string{""}, []string{""}},
		{"replaced", original, []string{"New & improved"}, []string{"New & improved"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entry := ui.EntryView{Entry: model.Entry{ID: uuid.New(), SummaryText: &tt.initial}}
			// Keep the success redirect on the same page.
			page := renderPage(t, EditPage(entry, "#done", nil))
			edits, err := json.Marshal(tt.edits)
			if err != nil {
				t.Fatal(err)
			}
			// Drive the rendered form after HTMX has bound its event handlers.
			page = strings.Replace(page, "</body>", `<script>
				window.addEventListener("load", () => {
					const summary = document.getElementById("summary");
					for (const value of `+string(edits)+`) {
						summary.value = value;
						summary.dispatchEvent(new Event("input", {bubbles: true}));
					}
					document.getElementById("notes").value = "updated notes";
					summary.form.requestSubmit();
				});
			</script></body>`, 1)

			var puts atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
				// Keep the page from fetching external fonts.
				w.Header().Set("Content-Security-Policy", "connect-src 'self'; style-src 'self' 'unsafe-inline'")
				_, _ = io.WriteString(w, page)
			})
			mux.HandleFunc("GET /static/htmx.min.js", func(w http.ResponseWriter, r *http.Request) {
				http.ServeFile(w, r, "../../../static/htmx.min.js")
			})
			mux.HandleFunc("PUT /api/entries/"+entry.ID.String(), func(w http.ResponseWriter, r *http.Request) {
				puts.Add(1)
				if err := r.ParseForm(); err != nil {
					t.Error(err)
				}
				if r.Header.Get("HX-Request") != "true" || r.PostForm.Get("notes") != "updated notes" {
					t.Error("expected an HTMX submission with updated notes")
				}
				if got := r.PostForm["summary"]; !slices.Equal(got, tt.want) {
					t.Errorf("submitted summary = %q, want %q", got, tt.want)
				}
				w.WriteHeader(http.StatusNoContent)
			})
			server := httptest.NewServer(mux)
			defer server.Close()
			visitInChrome(t, server.URL)
			if got := puts.Load(); got != 1 {
				t.Errorf("received %d edit PUTs, want 1", got)
			}
		})
	}
}

func visitInChrome(t *testing.T, url string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Give HTMX time to finish its asynchronous PUT before Chrome dumps the DOM and exits.
	cmd := exec.CommandContext(ctx, "google-chrome", // #nosec G204 -- only the local httptest server URL varies.
		"--headless", "--dump-dom", "--virtual-time-budget=5000", "--disable-background-networking", url)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("headless Chrome: %v\n%s", err, stderr.String())
	}
}
