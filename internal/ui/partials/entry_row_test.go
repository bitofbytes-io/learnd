package partials

import (
	"context"
	"strings"
	"testing"

	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/ui"
	"github.com/google/uuid"
)

func TestEntryRowPollsStatusOnlyWhileWorkIsPending(t *testing.T) {
	id := uuid.New()
	poll := []string{`hx-get="/entries/` + id.String() + `/status"`, `hx-trigger="every 5s"`, `hx-swap="outerHTML"`}
	tests := []struct {
		name           string
		enrichment     model.ProcessingStatus
		summary        model.ProcessingStatus
		summaryEnabled bool
		want           bool
	}{
		{"enrichment pending", model.StatusPending, model.StatusPending, false, true},
		{"enrichment processing", model.StatusProcessing, model.StatusPending, false, true},
		{"summary pending with summarizer", model.StatusOK, model.StatusPending, true, true},
		{"summary processing with summarizer", model.StatusOK, model.StatusProcessing, true, true},
		{"summary pending without summarizer", model.StatusOK, model.StatusPending, false, false},
		{"summary pending after failed enrichment", model.StatusFailed, model.StatusPending, true, false},
		{"summary pending after skipped enrichment", model.StatusSkipped, model.StatusPending, true, false},
		{"all done", model.StatusOK, model.StatusOK, true, false},
		{"summary failed", model.StatusOK, model.StatusFailed, true, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entry := ui.EntryView{
				Entry:          model.Entry{ID: id, EnrichmentStatus: tt.enrichment, SummaryStatus: tt.summary},
				SummaryEnabled: tt.summaryEnabled,
			}
			var b strings.Builder
			if err := EntryRow(entry).Render(t.Context(), &b); err != nil {
				t.Fatal(err)
			}
			if !tt.summaryEnabled && strings.Contains(b.String(), "Summary pending") {
				t.Error("summary pending badge shown with no provider")
			}
			// Only inspect the row itself. Its action buttons also use hx-swap.
			row, _, _ := strings.Cut(b.String(), ">")
			for _, attr := range poll {
				if strings.Contains(row, attr) != tt.want {
					t.Errorf("expected %s present = %t in %s", attr, tt.want, row)
				}
			}
		})
	}
}

func TestEntryRowTagLinksToTagFilter(t *testing.T) {
	tag := "go-lang"
	view := ui.EntryView{Entry: model.Entry{ID: uuid.New(), SourceURL: "https://example.test", Tag: &tag, EnrichmentStatus: model.StatusOK}}
	var b strings.Builder
	if err := EntryRow(view).Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	if want := `<a href="/?tag=go-lang" class="tag hover:underline"`; !strings.Contains(b.String(), want) {
		t.Fatalf("row missing tag filter link %s: %s", want, b.String())
	}
}

func TestBackfillPollsOnlyDuringProcessing(t *testing.T) {
	view := ui.EntryView{
		Entry:          model.Entry{EnrichmentBackfill: true, SummaryBackfill: true, EnrichmentStatus: model.StatusPending, SummaryStatus: model.StatusPending},
		SummaryEnabled: true,
	}
	if needsPolling(view) {
		t.Error("queued fetch polled")
	}
	view.EnrichmentStatus = model.StatusProcessing
	if !needsPolling(view) {
		t.Error("active fetch did not poll")
	}
	view.EnrichmentStatus = model.StatusOK
	if needsPolling(view) {
		t.Error("queued summary polled")
	}
	view.SummaryStatus = model.StatusProcessing
	if !needsPolling(view) {
		t.Error("active summary did not poll")
	}
}
