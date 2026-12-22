package pages

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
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
	full := ui.EntryView{
		Entry: model.Entry{
			ID:               id,
			CreatedAt:        time.Date(2025, time.March, 4, 10, 0, 0, 0, time.UTC),
			OccurredAt:       new(time.Date(2025, time.March, 3, 16, 30, 45, 123456000, time.UTC)),
			SourceURL:        "https://example.test/articles/go",
			Domain:           new("example.test"),
			Tag:              new("go-lang"),
			TimeSpentSeconds: new(1800),
			Quantity:         new(12),
			Notes:            new("read twice"),
			Title:            new("Go Tips"),
			Description:      new("A short intro"),
			SummaryText:      new("Summary body"),
			SourceType:       model.SourceTypePodcast, EnrichmentStatus: model.StatusOK,
		},
		SourceHref:     "https://example.test/articles/go",
		SummaryEnabled: true,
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
				"Mar 3, 2025, 4:30 PM",
				`value="2025-03-03T16:30"`,
				"Use saved date",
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
				`id="summary-error" role="alert"`,
				`hx-target="#summary-error" hx-swap="innerHTML"`,
				`<option value="podcast" selected>Podcast</option>`,
				`<a href="/?page=2" hx-boost="false"`,
				"Save Changes",
				"Re-fetch",
				"Re-summarize",
			},
			absent: []string{`<option value="youtube" selected`, `<option value="other" selected`, `name="occurred_at_offset"`, `step="1"`},
		},
		{
			name:     "entry without optional fields",
			entry:    bare,
			returnTo: "/",
			want: []string{
				`data-return-to="/"`,
				"Set activity date",
				`id="tag" name="tag" value=""`,
				`id="time_spent" name="time_spent" value=""`,
				`id="quantity" name="quantity" value=""`,
				`id="title" name="title" value=""`,
				`<option value="other" selected>Other</option>`,
				"not a link</span>",
				`<datalist id="tag-suggestions"></datalist>`,
			},
			absent: []string{"target=\"_blank\"", ">Domain<", "refresh-summary"},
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

func TestActivityChoiceWithHistoricalOffset(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	// Paris rolled back from +00:09:21 to UTC. The first local 23:55
	// started at 23:45:39 UTC.
	first := time.Date(1911, 3, 10, 23, 45, 55, 0, time.UTC)
	body := renderPage(t, activityTimeField(&first, loc))
	assertRendered(t, body, []string{`value="1911-03-10T23:55"`, `value="+00:09" checked`}, []string{`value="+00:00" checked`})
}

func TestEditPageSubmitsOnlyChanges(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	// The second occurrence of 1:30 AM, with precision hidden by the picker.
	occurred := time.Date(2026, 11, 1, 6, 30, 45, 123456000, time.UTC)
	const original = "First line\nSecond line"
	tests := []struct {
		name  string
		edits []map[string]string
		want  url.Values
	}{
		{"notes only", []map[string]string{{"notes": "updated notes"}}, url.Values{"notes": {"updated notes"}}},
		{"reverted", []map[string]string{{"summary": "draft", "title": "draft"}, {"summary": original, "title": ""}}, url.Values{}},
		{"cleared", []map[string]string{{"description": "", "summary": ""}}, url.Values{"description": {""}, "summary": {""}}},
		{"replaced", []map[string]string{{"summary": "New & improved", "title": "Title", "source_type": "article"}}, url.Values{"summary": {"New & improved"}, "title": {"Title"}, "source_type": {"article"}}},
		{"changed activity", []map[string]string{{"occurred_at": "2025-01-01T10:12"}}, url.Values{"occurred_at": {"2025-01-01T10:12"}}},
		{"cleared activity", []map[string]string{{"occurred_at": ""}}, url.Values{"occurred_at": {""}}},
		{"reverted activity", []map[string]string{{"occurred_at": "2026-12-16T11:00"}, {"occurred_at": "2026-11-01T01:30"}}, url.Values{}},
		{"changed occurrence", []map[string]string{{"occurred_at_offset": "-04:00"}}, url.Values{"occurred_at": {"2026-11-01T01:30"}, "occurred_at_offset": {"-04:00"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entry := ui.EntryView{Location: loc, Entry: model.Entry{
				ID: uuid.New(), SummaryText: new(original), Description: new("Old"),
				SourceType: model.SourceTypeOther, OccurredAt: &occurred,
			}}
			// Keep the success redirect on the same page.
			page := renderPage(t, EditPage(entry, "#done", nil))
			edits, err := json.Marshal(tt.edits)
			if err != nil {
				t.Fatal(err)
			}
			// Drive the rendered form after HTMX has bound its event handlers.
			page = strings.Replace(page, "</body>", `<script>
				window.addEventListener("load", () => {
					const form = document.querySelector('form[hx-put]');
					for (const changes of `+string(edits)+`) {
						for (const [name, value] of Object.entries(changes)) {
							const field = form.elements[name];
							field.value = value;
							// Radio groups expose a RadioNodeList, not a single input.
							if (field instanceof HTMLElement) {
								field.dispatchEvent(new Event("input", {bubbles: true}));
							}
						}
					}
					form.requestSubmit();
				});
			</script></body>`, 1)

			var puts atomic.Int32
			visitInChrome(t, page, "PUT /api/entries/"+entry.ID.String(), func(w http.ResponseWriter, r *http.Request) {
				puts.Add(1)
				if err := r.ParseForm(); err != nil {
					t.Error(err)
				}
				if r.Header.Get("HX-Request") != "true" || !reflect.DeepEqual(r.PostForm, tt.want) {
					t.Errorf("submitted fields = %q, want %q", r.PostForm, tt.want)
				}
				w.WriteHeader(http.StatusNoContent)
			})
			if got := puts.Load(); got != 1 {
				t.Errorf("received %d edit PUTs, want 1", got)
			}
		})
	}
}
