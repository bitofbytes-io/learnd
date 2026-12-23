package handler

import (
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/drywaters/learnd/internal/repository"
	"github.com/drywaters/learnd/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

type reportSeed struct {
	createdAt      time.Time
	url            string
	title          string
	tag            string
	sourceType     string
	timeSpent      *int
	runtimeSeconds *int
	notes          string
}

func newReportTestHandler(t *testing.T) (*ReportHandler, *pgxpool.Pool) {
	t.Helper()
	pool := testdb.New(t)
	return NewReportHandler(repository.NewEntryRepository(pool), newYork(t)), pool
}

func seedReportEntries(t *testing.T, pool *pgxpool.Pool, seeds ...reportSeed) {
	t.Helper()
	for _, s := range seeds {
		sourceType := s.sourceType
		if sourceType == "" {
			sourceType = "article"
		}
		_, err := pool.Exec(context.Background(), `
			INSERT INTO entries (created_at, source_url, normalized_url, title, tag, source_type,
			                     time_spent_seconds, runtime_seconds, notes)
			VALUES ($1, $2, $2, NULLIF($3, ''), NULLIF($4, ''), $5, $6, $7, NULLIF($8, ''))`,
			s.createdAt, s.url, s.title, s.tag, sourceType, s.timeSpent, s.runtimeSeconds, s.notes)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func serveReport(h http.HandlerFunc, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

// reportStat returns the number rendered above a summary card label.
func reportStat(t *testing.T, body, label string) string {
	t.Helper()
	re := regexp.MustCompile(`>([^<>]+)</div><div class="text-xs mt-1"[^>]*>` + regexp.QuoteMeta(label) + `</div>`)
	m := re.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("report body has no %q card: %s", label, body)
	}
	return strings.TrimSpace(m[1])
}

func newYork(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func midday(date string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", date+" 16:00")
	if err != nil {
		panic(err)
	}
	return t
}

func TestGetReportAggregatesEntriesInRange(t *testing.T) {
	h, pool := newReportTestHandler(t)
	seedReportEntries(t, pool,
		reportSeed{createdAt: midday("2026-03-09"), url: "https://example.test/before", tag: "outside", timeSpent: new(600)},
		reportSeed{createdAt: midday("2026-03-10"), url: "https://example.test/a", tag: "go", timeSpent: new(61)},
		reportSeed{createdAt: midday("2026-03-10"), url: "https://example.test/b", tag: "go", runtimeSeconds: new(61), sourceType: "youtube"},
		reportSeed{createdAt: midday("2026-03-11"), url: "https://example.test/c", tag: "db", timeSpent: new(120)},
		reportSeed{createdAt: midday("2026-03-11"), url: "https://example.test/d"},
		reportSeed{createdAt: midday("2026-03-12"), url: "https://example.test/after", tag: "outside", timeSpent: new(600)},
	)

	rec := serveReport(h.GetReport, "/api/reports?start=2026-03-10&end=2026-03-11")

	if rec.Code != http.StatusOK {
		t.Fatalf("GetReport() status = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if got := reportStat(t, body, "Total Entries"); got != "4" {
		t.Fatalf("Total Entries = %s, want 4", got)
	}
	// 61 + 61 + 120 seconds, rounded up once after summing.
	if got := reportStat(t, body, "Time Tracked"); got != "5 min" {
		t.Fatalf("Time Tracked = %s, want 5 min", got)
	}
	if got := reportStat(t, body, "Unique Tags"); got != "2" {
		t.Fatalf("Unique Tags = %s, want 2", got)
	}
	if got := reportStat(t, body, "Content Types"); got != "2" {
		t.Fatalf("Content Types = %s, want 2", got)
	}
	// Tags link to the filtered dashboard; untagged entries get their own row.
	for _, want := range []string{`<a href="/?tag=go" class="tag truncate"`, `<a href="/?tag=db" class="tag truncate"`, `>Untagged</span>`} {
		if !strings.Contains(body, want) {
			t.Fatalf("GetReport() body missing %q", want)
		}
	}
	if strings.Contains(body, "outside") {
		t.Fatal("GetReport() included entries outside the range")
	}
}

// reportWeekTitles returns the tooltips of the weekly chart's bars.
func reportWeekTitles(body string) []string {
	var titles []string
	for _, m := range regexp.MustCompile(`<title>(Week of [^<]+)</title>`).FindAllStringSubmatch(body, -1) {
		titles = append(titles, m[1])
	}
	return titles
}

func TestGetReportChartsTimeByWeekInConfiguredZone(t *testing.T) {
	h, pool := newReportTestHandler(t)
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	seedReportEntries(t, pool,
		reportSeed{createdAt: at("2026-03-03T16:00:00Z"), url: "https://example.test/tue", timeSpent: new(600)},
		// Monday in UTC but Sunday 23:30 EDT, so it belongs to the week of March 2.
		reportSeed{createdAt: at("2026-03-09T03:30:00Z"), url: "https://example.test/sunday-night", runtimeSeconds: new(1200)},
		reportSeed{createdAt: at("2026-03-10T16:00:00Z"), url: "https://example.test/next-week", timeSpent: new(3600)},
		reportSeed{createdAt: at("2026-03-24T16:00:00Z"), url: "https://example.test/untimed"},
		reportSeed{createdAt: at("2026-04-01T16:00:00Z"), url: "https://example.test/after", timeSpent: new(600)},
	)

	rec := serveReport(h.GetReport, "/api/reports?start=2026-03-04&end=2026-03-29")

	if rec.Code != http.StatusOK {
		t.Fatalf("GetReport() status = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	// The range starts on a Wednesday, so the first week only counts Mar 4-8;
	// the untimed week of Mar 23 gets no bar.
	want := []string{"Week of Mar 2: 20 min, 1 entry", "Week of Mar 9: 1 hr, 1 entry"}
	if got := reportWeekTitles(body); !slices.Equal(got, want) {
		t.Fatalf("week bars = %q, want %q", got, want)
	}
	for _, label := range []string{">Mar 2<", ">Mar 9<", ">Mar 16<", ">Mar 23<"} {
		if !strings.Contains(body, label) {
			t.Fatalf("GetReport() body missing week label %s", label)
		}
	}
	if strings.Contains(body, ">Mar 30<") {
		t.Fatal("GetReport() charted a week after the range")
	}
}

func TestTakeoutRuntimeIsEstimatedTime(t *testing.T) {
	h, pool := newReportTestHandler(t)
	// An explicit re-fetch can populate runtime without telling us how long the user watched.
	if _, err := pool.Exec(t.Context(), `
        INSERT INTO entries (source_url, normalized_url, source_type, occurred_at, youtube_takeout_at, runtime_seconds)
        VALUES ($1, $1, 'youtube', $2, $2, 600)`, "https://www.youtube.com/watch?v=TestVideo_1", midday("2026-03-10")); err != nil {
		t.Fatal(err)
	}
	const query = "?start=2026-03-09&end=2026-03-15"
	body := serveReport(h.GetReport, "/api/reports"+query).Body.String()
	if reportStat(t, body, "Total Entries") != "1" || reportStat(t, body, "Time Tracked") != "10 min" ||
		!strings.Contains(body, "Includes 10 min estimated") || !strings.Contains(body, "Week of Mar 9: 10 min") || strings.Contains(body, "Tag 1 YouTube") {
		t.Fatalf("unexpected estimate for an import: %s", body)
	}
	records := readCSV(t, serveReport(h.ExportCSV, "/api/reports/export"+query))
	if len(records) != 2 || records[1][5] != "10" {
		t.Fatalf("expected an estimated ten minutes, got %q", records)
	}
	if _, err := pool.Exec(t.Context(), "UPDATE entries SET time_spent_seconds = 180"); err != nil {
		t.Fatal(err)
	}
	body = serveReport(h.GetReport, "/api/reports"+query).Body.String()
	if reportStat(t, body, "Time Tracked") != "3 min" || strings.Contains(body, "estimated") {
		t.Fatal("logged time must replace the estimate")
	}
}

func TestTrackedSecondsUsesPositiveTimesAndWideTotals(t *testing.T) {
	h, pool := newReportTestHandler(t)
	date := midday("2026-03-10")
	seedReportEntries(t, pool,
		reportSeed{createdAt: date, url: "https://example.test/fallback", timeSpent: new(0), runtimeSeconds: new(120)},
		reportSeed{createdAt: date, url: "https://example.test/a", timeSpent: new(1200000000)},
		reportSeed{createdAt: date, url: "https://example.test/b", timeSpent: new(1200000000)},
	)
	const query = "?start=2026-03-10&end=2026-03-10"
	body := serveReport(h.GetReport, "/api/reports"+query).Body.String()
	if got := reportStat(t, body, "Time Tracked"); got != "666666 hr 42 min" {
		t.Errorf("total = %s", got)
	}
	records := readCSV(t, serveReport(h.ExportCSV, "/api/reports/export"+query))
	times := map[string]int{}
	for _, row := range records[1:] {
		times[row[5]]++
	}
	if times["2"] != 1 || times["20000000"] != 2 {
		t.Errorf("exported minutes: %v", times)
	}
}

func TestGetReportCountsDaysLearnedThisMonth(t *testing.T) {
	h, pool := newReportTestHandler(t)
	local := func(month time.Month, day, hour, min, sec int) time.Time {
		return time.Date(2026, month, day, hour, min, sec, 0, h.loc)
	}
	// Just after midnight on Sunday, October 18, in New York.
	h.now = func() time.Time { return local(time.October, 18, 0, 0, 30) }
	seedReportEntries(t, pool,
		reportSeed{createdAt: local(time.October, 18, 0, 0, 10), url: "https://example.test/today"},
		reportSeed{createdAt: local(time.October, 18, 0, 0, 20), url: "https://example.test/today-again"},
		reportSeed{createdAt: local(time.October, 17, 23, 59, 59), url: "https://example.test/yesterday"},
		reportSeed{createdAt: local(time.October, 1, 0, 0, 0), url: "https://example.test/first"},
		reportSeed{createdAt: local(time.September, 30, 23, 59, 59), url: "https://example.test/last-month"},
		reportSeed{createdAt: local(time.October, 19, 0, 0, 0), url: "https://example.test/tomorrow"},
	)

	// The count covers this month whatever range the report shows.
	body := serveReport(h.GetReport, "/api/reports?start=2026-03-01&end=2026-03-07").Body.String()

	want := `Learned on <span class="font-medium" style="color: var(--color-ink);">3</span> of 18 days this month`
	if !strings.Contains(body, want) {
		t.Fatalf("GetReport() body missing %q: %s", want, body)
	}
}

func TestReportEndpointsRejectInvalidDates(t *testing.T) {
	h := NewReportHandler(nil, time.UTC)
	for _, target := range []string{"?start=2026-13-01", "?end=yesterday", "?start=2026-03-02&end=2026-03-01", "?start=03/10/2026&end=2026-03-11"} {
		for name, fn := range map[string]http.HandlerFunc{"GetReport": h.GetReport, "ExportCSV": h.ExportCSV} {
			rec := serveReport(fn, "/api/reports"+target)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("%s(%s) status = %d, want 400", name, target, rec.Code)
			}
		}
	}
}

func readCSV(t *testing.T, rec *httptest.ResponseRecorder) [][]string {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("ExportCSV() status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/csv" {
		t.Fatalf("Content-Type = %q, want text/csv", got)
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "attachment; filename=learnd-export-") {
		t.Fatalf("Content-Disposition = %q", got)
	}
	records, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	return records
}

func TestExportCSVWritesEntriesInRange(t *testing.T) {
	h, pool := newReportTestHandler(t)
	seedReportEntries(t, pool,
		reportSeed{createdAt: midday("2026-03-09"), url: "https://example.test/before"},
		reportSeed{createdAt: midday("2026-03-10"), url: "https://example.test/older", title: "=HYPERLINK(\"x\")",
			tag: "go", runtimeSeconds: new(90), notes: "+1 note"},
		reportSeed{createdAt: midday("2026-03-11"), url: "https://example.test/newer", title: "Plain, with comma",
			tag: "db", sourceType: "podcast", timeSpent: new(120), runtimeSeconds: new(9999)},
		reportSeed{createdAt: midday("2026-03-12"), url: "https://example.test/after"},
	)

	_, err := pool.Exec(t.Context(), `
		INSERT INTO entries (created_at, occurred_at, source_url, normalized_url)
		VALUES ('2026-04-01 16:00Z', '2026-03-11 14:03:05.123456Z',
				'https://example.test/backdate', 'https://example.test/backdate')`)
	if err != nil {
		t.Fatal(err)
	}
	records := readCSV(t, serveReport(h.ExportCSV, "/api/reports/export?start=2026-03-10&end=2026-03-11"))

	want := [][]string{
		{"Date", "URL", "Title", "Type", "Tags", "Time (min)", "Quantity", "Notes", "Summary", "Watched/listened at", "Created at"},
		{"2026-03-11", "https://example.test/newer", "Plain, with comma", "podcast", "db", "2", "", "", "", "", "2026-03-11T12:00:00-04:00"},
		{"2026-03-11", "https://example.test/backdate", "", "other", "", "", "", "", "", "2026-03-11T10:03:05.123456-04:00", "2026-04-01T12:00:00-04:00"},
		{"2026-03-10", "https://example.test/older", "'=HYPERLINK(\"x\")", "article", "go", "2", "", "'+1 note", "", "", "2026-03-10T12:00:00-04:00"},
	}
	if !reflect.DeepEqual(records, want) {
		t.Fatalf("CSV = %q\nwant %q", records, want)
	}
}

func TestExportCSVPagesThroughEveryEntry(t *testing.T) {
	h, pool := newReportTestHandler(t)
	// The newest entry is alone, then pairs share timestamps across both page boundaries.
	const total = 2*csvPageSize + 2
	_, err := pool.Exec(context.Background(), `
		INSERT INTO entries (created_at, occurred_at, source_url, normalized_url)
		SELECT CASE WHEN n % 2 = 0 THEN activity_time + INTERVAL '9 months' ELSE activity_time END,
		       CASE WHEN n % 2 = 0 THEN activity_time END,
		       'https://example.test/' || n, 'https://example.test/' || n
		FROM generate_series(1, $1) AS n
		CROSS JOIN LATERAL (SELECT TIMESTAMPTZ '2026-03-10 12:00:00Z' + make_interval(secs => n / 2) AS activity_time) AS dates`, total)
	if err != nil {
		t.Fatal(err)
	}

	records := readCSV(t, serveReport(h.ExportCSV, "/api/reports/export?start=2026-03-10&end=2026-03-10"))

	if len(records) != total+1 {
		t.Fatalf("CSV rows = %d, want %d plus header", len(records)-1, total)
	}
	seen := make(map[string]bool, total)
	for _, record := range records[1:] {
		if seen[record[1]] {
			t.Fatalf("URL %s exported twice", record[1])
		}
		seen[record[1]] = true
	}
	if records[1][1] != fmt.Sprintf("https://example.test/%d", total) {
		t.Fatalf("first row = %s, want newest entry first", records[1][1])
	}
}

type csvWriterWithEdit struct {
	*httptest.ResponseRecorder
	edit func()
}

func (w *csvWriterWithEdit) Write(p []byte) (int, error) {
	if w.edit != nil {
		edit := w.edit
		w.edit = nil
		edit()
	}
	return w.ResponseRecorder.Write(p)
}

func TestExportCSVSnapshotSurvivesActivityEdits(t *testing.T) {
	h, pool := newReportTestHandler(t)
	const total = csvPageSize + 2
	_, err := pool.Exec(t.Context(), `
		INSERT INTO entries (created_at, occurred_at, source_url, normalized_url)
		SELECT TIMESTAMPTZ '2026-04-01 16:00Z',
		       TIMESTAMPTZ '2026-03-10 12:00Z' + make_interval(secs => n),
		       'https://example.test/' || n, 'https://example.test/' || n
		FROM generate_series(1, $1) AS n`, total)
	if err != nil {
		t.Fatal(err)
	}
	writer := &csvWriterWithEdit{ResponseRecorder: httptest.NewRecorder(), edit: func() {
		// A previously read row moves behind the cursor; an unread row moves ahead.
		_, err := pool.Exec(t.Context(), `
			UPDATE entries SET occurred_at = CASE WHEN source_url = $1
				THEN TIMESTAMPTZ '2026-03-10 11:59:59Z' ELSE TIMESTAMPTZ '2026-03-10 23:00Z' END
			WHERE source_url IN ($1, 'https://example.test/1')`, fmt.Sprintf("https://example.test/%d", total))
		if err != nil {
			t.Fatal(err)
		}
	}}
	h.ExportCSV(writer, httptest.NewRequest(http.MethodGet, "/api/reports/export?start=2026-03-10&end=2026-03-10", nil))
	records := readCSV(t, writer.ResponseRecorder)
	if len(records) != total+1 {
		t.Fatalf("got %d CSV rows, want %d", len(records), total+1)
	}
	for i, row := range records[1:] {
		if want := fmt.Sprintf("https://example.test/%d", total-i); row[1] != want {
			t.Fatalf("row %d = %s, want %s; an edit moved a row across the cursor", i, row[1], want)
		}
	}
}

// LRN-8: report days are calendar days in the configured zone, and the end
// day runs up to, not including, the following midnight.
func TestReportsUseConfiguredTimeZoneDays(t *testing.T) {
	h, pool := newReportTestHandler(t)
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	seedReportEntries(t, pool,
		reportSeed{createdAt: at("2026-03-10T03:30:00Z"), url: "https://example.test/previous-evening"}, // Mar 9, 23:30 EDT
		reportSeed{createdAt: at("2026-03-10T04:30:00Z"), url: "https://example.test/first-day"},        // Mar 10, 00:30 EDT
		reportSeed{createdAt: at("2026-03-12T03:59:59.5Z"), url: "https://example.test/last-moment"},    // Mar 11, 23:59:59.5 EDT
		reportSeed{createdAt: at("2026-03-12T04:00:00Z"), url: "https://example.test/next-midnight"},    // Mar 12, 00:00 EDT
	)
	const query = "?start=2026-03-10&end=2026-03-11"

	rec := serveReport(h.GetReport, "/api/reports"+query)
	if got := reportStat(t, rec.Body.String(), "Total Entries"); got != "2" {
		t.Fatalf("Total Entries = %s, want 2", got)
	}

	records := readCSV(t, serveReport(h.ExportCSV, "/api/reports/export"+query))
	want := [][]string{
		{"Date", "URL", "Title", "Type", "Tags", "Time (min)", "Quantity", "Notes", "Summary", "Watched/listened at", "Created at"},
		{"2026-03-11", "https://example.test/last-moment", "", "article", "", "", "", "", "", "", "2026-03-11T23:59:59.5-04:00"},
		{"2026-03-10", "https://example.test/first-day", "", "article", "", "", "", "", "", "", "2026-03-10T00:30:00-04:00"},
	}
	if !reflect.DeepEqual(records, want) {
		t.Fatalf("CSV = %q\nwant %q", records, want)
	}
}
