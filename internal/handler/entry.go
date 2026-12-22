package handler

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/drywaters/learnd/internal/activitytime"
	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/repository"
	"github.com/drywaters/learnd/internal/ui"
	"github.com/drywaters/learnd/internal/ui/pages"
	"github.com/drywaters/learnd/internal/ui/partials"
	"github.com/drywaters/learnd/internal/urlutil"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// EntryHandler handles the dashboard and entry operations
type EntryHandler struct {
	entryRepo      EntryRepo
	summaryEnabled bool
	loc            *time.Location
}

// NewEntryHandler creates a new EntryHandler
func NewEntryHandler(entryRepo EntryRepo, summaryEnabled bool, loc *time.Location) *EntryHandler {
	return &EntryHandler{
		entryRepo:      entryRepo,
		summaryEnabled: summaryEnabled,
		loc:            loc,
	}
}

// RegisterRoutes mounts the dashboard and entry operations on an authenticated router.
func (h *EntryHandler) RegisterRoutes(r chi.Router) {
	r.Get("/", h.CapturePage)
	r.Post("/api/entries", h.Create)
	r.Put("/api/entries/{id}", h.Update)
	r.Delete("/api/entries/{id}", h.Delete)
	r.Post("/api/entries/retry-failed", h.RetryFailed)
	r.Post("/api/entries/{id}/refresh-enrichment", h.RefreshEnrichment)
	r.Post("/api/entries/{id}/refresh-summary", h.RefreshSummary)
	r.Get("/entries/{id}/status", h.Status)
	r.Get("/entries/{id}/edit", h.EditPage)
}

func entryFieldError(w http.ResponseWriter, r *http.Request, err error) {
	// Older forms always submit the offset field and only have #form-error.
	hasPicker := r.Header.Get("HX-Request") == "true" && !r.PostForm.Has("occurred_at_offset")
	if repeated, ok := errors.AsType[*activitytime.RepeatedTime](err); ok && hasPicker {
		w.Header().Set("HX-Retarget", "#activity-choice")
		w.Header().Set("HX-Reswap", "innerHTML")
		w.WriteHeader(http.StatusUnprocessableEntity)
		if err := pages.ActivityChoice(repeated, nil).Render(r.Context(), w); err != nil {
			slog.Warn("response render stopped", "error", err)
		}
		return
	}
	formError(w, err.Error())
}

// Create handles creating a new entry
func (h *EntryHandler) Create(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if err := r.ParseForm(); err != nil {
		formError(w, "Invalid form data")
		return
	}

	sourceURL, normalizedURL, err := urlutil.SourceURLs(r.FormValue("url"))
	if err != nil {
		formError(w, err.Error())
		return
	}

	fields, err := parseEntryFields(r.Form, h.loc)
	if err != nil {
		entryFieldError(w, r, err)
		return
	}

	allowDuplicate := r.FormValue("allow_duplicate") == "1"

	if !allowDuplicate {
		existing, err := h.entryRepo.GetLatestByNormalizedURL(ctx, normalizedURL)
		if err != nil {
			formError(w, "Failed to check duplicates")
			return
		}
		if existing != nil {
			if err := partials.DuplicateWarning(true, existing.Title, existing.CreatedAt.In(h.loc)).Render(ctx, w); err != nil {
				slog.Warn("response render stopped", "error", err)
			}
			return
		}
	}

	input := &model.CreateEntryInput{
		SourceURL:        sourceURL,
		NormalizedURL:    normalizedURL,
		OccurredAt:       fields.OccurredAt.Value,
		Tag:              fields.Tag.Value,
		TimeSpentSeconds: fields.TimeSpentSeconds.Value,
		Quantity:         fields.Quantity.Value,
		Notes:            fields.Notes.Value,
	}
	entry, err := h.entryRepo.Create(ctx, input)
	if err != nil {
		formError(w, "Failed to create entry")
		return
	}

	slog.Info("entry created", "entry_id", entry.ID, "allow_duplicate", allowDuplicate)
	if redirectURL := captureRedirectAfterCreate(r); redirectURL != "" {
		w.Header().Set("HX-Redirect", redirectURL)
		w.WriteHeader(http.StatusOK)
		return
	}

	w.Header().Set("X-Entry-Created", "true")

	// Trigger toast and return the new entry row
	h.htmxToast(w, "Entry saved", &entry.ID)

	h.renderDuplicateRows(w, r, entry.NormalizedURL, entry)

	// Render OOB swap to remove empty state
	if err := partials.EmptyState(false, true).Render(ctx, w); err != nil {
		slog.Warn("response render stopped", "error", err)
		return
	}

	// Clear duplicate warning
	if err := partials.DuplicateWarning(false, "", time.Time{}).Render(ctx, w); err != nil {
		slog.Warn("response render stopped", "error", err)
		return
	}

	// Clear form error
	if _, err := fmt.Fprint(w, `<div id="form-error" hx-swap-oob="true"></div>`); err != nil {
		slog.Warn("response write stopped", "error", err)
	}
}

// EditPage renders the edit form for an entry
func (h *EntryHandler) EditPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	id, ok := parseEntryID(w, r)
	if !ok {
		return
	}

	entry := h.loadEntry(w, r, id)
	if entry == nil {
		return
	}

	entryView := h.entryView(entry)
	returnTo := sanitizeReturnTo(r.URL.Query().Get("return_to"))
	// Tag suggestions are a convenience; the form still works without them.
	tags, err := h.entryRepo.ListTags(ctx)
	if err != nil {
		slog.Warn("failed to list tags", "handler", "EditPage", "id", id, "error", err)
	}
	if err := pages.EditPage(entryView, returnTo, tags).Render(ctx, w); err != nil {
		slog.Warn("response render stopped", "error", err)
		return
	}
}

// Update updates an entry. Form fields the request omits keep their stored
// values; a field sent empty is cleared. The edit form discards the response
// body (hx-swap="none"), so only the toast trigger is sent.
func (h *EntryHandler) Update(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	id, ok := parseEntryID(w, r)
	if !ok {
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form data", http.StatusBadRequest)
		return
	}

	input, err := parseEntryFields(r.Form, h.loc)
	if err != nil {
		entryFieldError(w, r, err)
		return
	}

	entry, err := h.entryRepo.Update(ctx, id, input)
	if err == nil && entry == nil {
		err = repository.ErrEntryNotFound
	}
	if !entryResult(w, id, err, "update entry") {
		return
	}
	slog.Info("entry updated", "entry_id", entry.ID)
	h.htmxToast(w, "Entry updated", &entry.ID)
	w.WriteHeader(http.StatusOK)
}

// Delete removes an entry
func (h *EntryHandler) Delete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	id, ok := parseEntryID(w, r)
	if !ok {
		return
	}

	normalizedURL, err := h.entryRepo.Delete(ctx, id)
	if !entryResult(w, id, err, "delete entry") {
		return
	}
	slog.Info("entry deleted", "entry_id", id)

	if redirectURL := htmxCurrentPath(r); redirectURL != "" {
		w.Header().Set("HX-Redirect", redirectURL)
		w.WriteHeader(http.StatusOK)
		return
	}

	h.htmxToast(w, "Entry deleted", &id)

	count, err := h.entryRepo.CountFiltered(ctx, repository.ListOptions{})
	if err != nil {
		count = 0
	}

	if err := partials.EmptyState(count == 0, true).Render(ctx, w); err != nil {
		slog.Warn("response render stopped", "error", err)
		return
	}

	h.renderDuplicateRows(w, r, normalizedURL, nil)
}

// RefreshEnrichment resets enrichment status to pending
func (h *EntryHandler) RefreshEnrichment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	id, ok := parseEntryID(w, r)
	if !ok {
		return
	}

	entry, err := h.entryRepo.ResetEnrichment(ctx, id)
	if !entryResult(w, id, err, "reset enrichment") {
		return
	}
	slog.Info("entry enrichment queued", "entry_id", id)
	h.htmxToast(w, "Enrichment queued", &id)
	// The editor only needs the toast. A retry from the list also swaps the row.
	if r.Header.Get("HX-Trigger") == "refetch-metadata" {
		return
	}
	h.renderRowUpdate(w, r, entry)
}

// RefreshSummary targets only the editor's summary error. An empty success
// response clears a prior error without losing unsaved edits or form errors.
func (h *EntryHandler) RefreshSummary(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	id, ok := parseEntryID(w, r)
	if !ok {
		return
	}

	if !h.summaryEnabled {
		htmxError(w, "#summary-error", "Automatic summaries are disabled")
		return
	}
	err := h.entryRepo.ResetSummary(ctx, id)
	if errors.Is(err, repository.ErrEnrichmentRequired) || errors.Is(err, repository.ErrSummaryContentRequired) {
		htmxError(w, "#summary-error", err.Error())
		return
	}
	if !entryResult(w, id, err, "reset summary") {
		return
	}
	slog.Info("entry summary queued", "entry_id", id)
	h.htmxToast(w, "Summary queued", &id)
	w.WriteHeader(http.StatusOK)
}

// RetryFailed requeues failed enrichments and summaries in bulk, up to
// repository.MaxBulkRetry of each per request. The dashboard reloads afterward
// so the banner count and rows reflect the new state.
func (h *EntryHandler) RetryFailed(w http.ResponseWriter, r *http.Request) {
	requeued, err := h.entryRepo.RetryFailedJobs(r.Context(), h.summaryEnabled)
	if err != nil {
		slog.Error("failed to retry failed jobs", "handler", "RetryFailed", "error", err)
		http.Error(w, "Failed to retry failed entries", http.StatusInternalServerError)
		return
	}
	slog.Info("failed jobs requeued", "enrichment", requeued.Enrichment, "summary", requeued.Summary)

	if requeued.Enrichment+requeued.Summary == 0 {
		h.htmxToast(w, "No failed entries to retry", nil)
		w.WriteHeader(http.StatusOK)
		return
	}
	redirectURL := dashboardReturnTo(r)
	if redirectURL == "" {
		redirectURL = "/"
	}
	w.Header().Set("HX-Redirect", redirectURL)
	w.WriteHeader(http.StatusOK)
}

// Status returns the status partial for an entry (for polling)
func (h *EntryHandler) Status(w http.ResponseWriter, r *http.Request) {
	id, ok := parseEntryID(w, r)
	if !ok {
		return
	}

	entry := h.loadEntry(w, r, id)
	if entry == nil {
		return
	}

	h.renderRowUpdate(w, r, entry)
}

// matchesDashboardFilter reports whether entry id still matches the filters of
// the dashboard that sent the request. It reports true when the request is not
// from a filtered dashboard or the check fails, so the row keeps updating.
func (h *EntryHandler) matchesDashboardFilter(r *http.Request, id uuid.UUID, filter ui.DashboardFilter) bool {
	if !filter.Active() {
		return true
	}
	opts := dashboardListOptions(filter)
	opts.ID = &id
	count, err := h.entryRepo.CountFiltered(r.Context(), opts)
	if err != nil {
		slog.Error("failed to check dashboard filter", "handler", "Status", "id", id, "error", err)
		return true
	}
	return count > 0
}

func (h *EntryHandler) loadEntry(w http.ResponseWriter, r *http.Request, id uuid.UUID) *model.Entry {
	entry, err := h.entryRepo.GetByID(r.Context(), id)
	if err == nil && entry == nil {
		err = repository.ErrEntryNotFound
	}
	if !entryResult(w, id, err, "get entry") {
		return nil
	}
	return entry
}

func entryResult(w http.ResponseWriter, id uuid.UUID, err error, action string) bool {
	if err == nil {
		return true
	}
	if errors.Is(err, repository.ErrEntryNotFound) {
		http.Error(w, "Entry not found", http.StatusNotFound)
	} else {
		slog.Error("failed to "+action, "id", id, "error", err)
		http.Error(w, "Failed to "+action, http.StatusInternalServerError)
	}
	return false
}

// parseEntryID reads the {id} route parameter. When it is not a UUID it writes
// a 400 response and returns false.
func parseEntryID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid ID", http.StatusBadRequest)
		return uuid.Nil, false
	}
	return id, true
}
