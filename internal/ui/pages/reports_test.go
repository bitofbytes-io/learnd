package pages

import (
	"html"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/drywaters/learnd/internal/ui/partials"
)

func TestReportsPage(t *testing.T) {
	tests := []struct {
		name        string
		start, end  string
		bookmarklet string
		want        []string
		absent      []string
	}{
		{
			name:  "date range",
			start: "2025-01-01",
			end:   "2025-01-31",
			want: []string{
				"<title>Reports - learnd</title>",
				`id="report-form"`,
				`hx-get="/api/reports"`,
				`hx-target="#report-results"`,
				`id="start" name="start" value="2025-01-01"`,
				`id="end" name="end" value="2025-01-31"`,
				`href="/api/reports/export?start=2025-01-01&amp;end=2025-01-31"`,
				`<div id="report-results">`,
				"Loading report…",
				`action="/logout"`,
				"Generate Report",
			},
			absent: []string{`id="bookmarklet"`},
		},
		{
			name:        "bookmarklet",
			start:       "2025-01-01",
			end:         "2025-01-31",
			bookmarklet: "javascript:void(0)",
			want:        []string{`id="bookmarklet"`, `href="javascript:void(0)"`, "Save to learnd"},
		},
		{
			name:   "empty range",
			want:   []string{`href="/api/reports/export?start=&amp;end="`},
			absent: []string{`id="bookmarklet"`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertRendered(t, renderPage(t, ReportsPage(tt.start, tt.end, tt.bookmarklet)), tt.want, tt.absent)
		})
	}
}

func TestReportRefreshesOnDateEdit(t *testing.T) {
	page := renderPage(t, ReportsPage("2025-01-01", "2025-01-31", ""))
	page = strings.Replace(page, "</body>", `<script>
 const form = document.getElementById('report-form');
 document.getElementById('report-results').addEventListener('htmx:afterSwap', () => {
   const end = form.elements.end;
   end.value = '2024-12-31';
   end.dispatchEvent(new Event('input',{bubbles:true}));
   if (document.getElementById('report-results').textContent !== 'Choose a valid date range.') return;
   end.value = '2025-02-14';
   end.dispatchEvent(new Event('change',{bubbles:true}));
 },{once:true});
 </script></body>`, 1)
	dom := visitInChrome(t, page, "GET /api/reports", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "Report through "+html.EscapeString(r.URL.Query().Get("end")))
	})
	assertRendered(t, dom, []string{"Report through 2025-02-14", "/api/reports/export?start=2025-01-01&amp;end=2025-02-14"}, []string{"Report through 2025-01-31"})
}

func TestTagRequestFailureClearsStaleResults(t *testing.T) {
	page := renderPage(t, ReportsPage("2025-01-01", "2025-01-31", ""))
	report := renderPage(t, partials.ReportResults(partials.ReportData{
		Start: "2025-01-01", End: "2025-01-31", TagBatchSize: 1, ByTag: []partials.TagReport{{Count: 1}},
	}))
	page = strings.Replace(page, "</body>", `<script>
 const results = document.getElementById('report-results');
 results.addEventListener('htmx:afterSettle', () => results.querySelector('button').click(), {once:true});
 </script></body>`, 1)
	dom := visitInChrome(t, page, "/api/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, report)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/reports/tag-imports" || r.URL.Query().Get("start") != "2025-01-01" || r.URL.Query().Get("end") != "2025-01-31" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		http.Error(w, "failed", http.StatusInternalServerError)
	})
	assertRendered(t, dom, []string{">Could not confirm whether tags were saved."}, []string{"Tag 1 YouTube entry"})
}
