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
	"github.com/google/uuid"
)

func buildEntryView(entry *model.Entry, summaryEnabled bool) ui.EntryView {
	sourceHref, hasSourceHref := urlutil.SafeLinkURL(entry.SourceURL)
	return ui.EntryView{
		Entry:          *entry,
		SourceHref:     sourceHref,
		HasSourceHref:  hasSourceHref,
		SummaryEnabled: summaryEnabled,
	}
}

func (h *EntryHandler) entryView(entry *model.Entry) ui.EntryView {
	view := buildEntryView(entry, h.summaryEnabled)
	view.Location = h.loc
	return view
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
func (h *EntryHandler) renderRow(w http.ResponseWriter, r *http.Request, entry *model.Entry) {
	entryView := h.buildEntryViews(r.Context(), []model.Entry{*entry}, dashboardReturnTo(r))[0]
	if err := partials.EntryRow(entryView).Render(r.Context(), w); err != nil {
		slog.Warn("response render stopped", "error", err)
		return
	}
}

// renderFailedBanner re-renders the dashboard's failed-jobs banner out of band,
// so its count follows the rows as they fail or are retried.
func (h *EntryHandler) renderFailedBanner(w http.ResponseWriter, r *http.Request) {
	var filter ui.DashboardFilter
	if parsed, err := url.Parse(dashboardReturnTo(r)); err == nil {
		filter = parseDashboardFilter(parsed.Query())
	}
	failed := h.failedEntryCount(r.Context())
	if err := pages.FailedJobsBanner(filter, failed, true).Render(r.Context(), w); err != nil {
		slog.Warn("response render stopped", "error", err)
	}
}

// Bound the non-redirect response to one dashboard page. Badges still
// include matches outside this page.
func (h *EntryHandler) renderDuplicateRows(w http.ResponseWriter, r *http.Request, normalizedURL string, skipID uuid.UUID) {
	if normalizedURL == "" {
		return
	}
	duplicates, err := h.entryRepo.List(r.Context(), repository.ListOptions{NormalizedURL: normalizedURL, Limit: dashboardPageSize})
	if err != nil {
		return
	}
	for _, duplicateView := range h.buildEntryViews(r.Context(), duplicates, "") {
		if duplicateView.ID == skipID {
			continue
		}
		duplicateView.SwapOOB = true
		if err := partials.EntryRow(duplicateView).Render(r.Context(), w); err != nil {
			slog.Warn("response render stopped", "error", err)
			return
		}
	}
}
