package handler

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/repository"
	"github.com/drywaters/learnd/internal/ui"
	"github.com/drywaters/learnd/internal/ui/pages"
	"github.com/drywaters/learnd/internal/ui/partials"
	"github.com/drywaters/learnd/internal/urlutil"
)

func (h *EntryHandler) entryView(entry *model.Entry) ui.EntryView {
	// Invalid legacy URLs are displayed as plain text.
	href, _ := urlutil.ValidateSourceURL(entry.SourceURL)
	return ui.EntryView{
		Entry:          *entry,
		SourceHref:     href,
		SummaryEnabled: h.summaryEnabled,
		Location:       h.loc,
	}
}

// duplicateKey is the URL that entries are grouped by when counting duplicates.
func duplicateKey(entry *model.Entry) string {
	if entry.NormalizedURL != "" {
		return entry.NormalizedURL
	}
	return entry.SourceURL
}

// buildEntryViews counts duplicates in one query for a dashboard page or a single row.
func (h *EntryHandler) buildEntryViews(ctx context.Context, entries []model.Entry, returnTo string) []ui.EntryView {
	keys := make([]string, 0, len(entries))
	for i := range entries {
		if key := duplicateKey(&entries[i]); key != "" {
			keys = append(keys, key)
		}
	}

	counts, err := h.entryRepo.GetDuplicateCountsByNormalizedURL(ctx, keys)
	if err != nil {
		counts = nil
	}

	views := make([]ui.EntryView, len(entries))
	for i := range entries {
		entry := &entries[i]
		views[i] = h.entryView(entry)
		views[i].DuplicateCount = max(1, counts[duplicateKey(entry)])
		views[i].EditURL = entryEditURL(entry.ID.String(), returnTo)
	}
	return views
}

// renderRow writes the entry's row, keeping the dashboard page in its edit link.
func (h *EntryHandler) renderRow(w http.ResponseWriter, r *http.Request, entry *model.Entry, returnTo string) {
	entryView := h.buildEntryViews(r.Context(), []model.Entry{*entry}, returnTo)[0]
	if err := partials.EntryRow(entryView).Render(r.Context(), w); err != nil {
		slog.Warn("response render stopped", "error", err)
		return
	}
}

// A status change may remove the row from a filtered page. Refresh the
// count and pagination too, without discarding the capture form.
func (h *EntryHandler) renderRowUpdate(w http.ResponseWriter, r *http.Request, entry *model.Entry) {
	returnTo := dashboardReturnTo(r)
	var filter ui.DashboardFilter
	if parsed, err := url.Parse(returnTo); err == nil {
		filter = parseDashboardFilter(parsed.Query())
	}
	if h.matchesDashboardFilter(r, entry.ID, filter) {
		h.renderRow(w, r, entry, returnTo)
	} else {
		w.Header().Set("HX-Trigger-After-Swap", "refreshEntries")
	}
	failed := h.failedEntryCount(r.Context())
	if err := pages.FailedJobsBanner(filter, failed, true).Render(r.Context(), w); err != nil {
		slog.Warn("response render stopped", "error", err)
	}
}

// The non-redirect response starts with the new entry (for a create), then
// swaps matching rows out of band. Load at most one page and count once,
// including matches outside that page.
func (h *EntryHandler) renderDuplicateRows(w http.ResponseWriter, r *http.Request, normalizedURL string, created *model.Entry) {
	var entries []model.Entry
	if created != nil {
		entries = append(entries, *created)
	}
	if normalizedURL != "" {
		duplicates, err := h.entryRepo.List(r.Context(), repository.ListOptions{NormalizedURL: normalizedURL, Limit: dashboardPageSize})
		if err != nil {
			slog.Warn("failed to list duplicates", "error", err)
		}
		for _, entry := range duplicates {
			if created == nil || entry.ID != created.ID {
				entries = append(entries, entry)
			}
		}
	}
	for i, view := range h.buildEntryViews(r.Context(), entries, "") {
		view.SwapOOB = created == nil || i > 0
		if err := partials.EntryRow(view).Render(r.Context(), w); err != nil {
			slog.Warn("response render stopped", "error", err)
			return
		}
	}
}
