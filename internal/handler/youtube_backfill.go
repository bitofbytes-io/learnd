package handler

import (
	"log/slog"
	"net/http"

	"github.com/drywaters/learnd/internal/ui/pages"
)

func (h *YouTubeImportHandler) backfillView(r *http.Request) pages.YouTubeBackfillView {
	view := pages.YouTubeBackfillView{Options: h.backfill}
	if h.repo != nil {
		status, err := h.repo.YouTubeBackfillStatus(r.Context(), h.backfill)
		if err != nil {
			slog.Error("load YouTube backfill status")
			view.Error = "Could not load progress. Refresh the page to try again."
		}
		view.Status = status
	}
	return view
}

func (h *YouTubeImportHandler) BackfillStatus(w http.ResponseWriter, r *http.Request) {
	h.renderBackfill(w, r, "")
}

func (h *YouTubeImportHandler) Backfill(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	var err error
	switch r.PostFormValue("action") {
	case "start":
		// Another replica or a configuration change must not add a recipient
		// that was absent from the disclosure on the submitted form.
		if (r.PostFormValue("youtube") == "on") != h.backfill.YouTube ||
			(r.PostFormValue("gemini") == "on") != h.backfill.Gemini {
			h.renderBackfill(w, r, "The available providers changed. Refresh the page to review them before starting.")
			return
		}
		err = h.repo.StartYouTubeBackfill(r.Context(), h.backfill)
	case "pause":
		err = h.repo.PauseYouTubeBackfill(r.Context(), true, r.PostFormValue("revision"))
	case "resume":
		err = h.repo.PauseYouTubeBackfill(r.Context(), false, r.PostFormValue("revision"))
	default:
		http.Error(w, "Unknown backfill action", http.StatusBadRequest)
		return
	}
	if err != nil {
		slog.Error("update YouTube backfill")
		h.renderBackfill(w, r, "Could not confirm the change. Refresh the page to check progress.")
		return
	}
	if r.Header.Get("HX-Request") != "true" {
		http.Redirect(w, r, "/imports/youtube#youtube-backfill", http.StatusSeeOther)
		return
	}
	h.BackfillStatus(w, r)
}

func (h *YouTubeImportHandler) renderBackfill(w http.ResponseWriter, r *http.Request, msg string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	view := h.backfillView(r)
	if msg != "" {
		w.WriteHeader(http.StatusUnprocessableEntity)
		view.Error = msg
	}
	if err := pages.YouTubeBackfillPanel(view).Render(r.Context(), w); err != nil {
		slog.Warn("YouTube backfill render stopped")
	}
}
