package handler

import (
	"log/slog"
	"net/http"

	"github.com/drywaters/learnd/internal/ui/pages"
)

func (h *YouTubeImportHandler) backfillView(r *http.Request) pages.YouTubeBackfillView {
	view := pages.YouTubeBackfillView{Options: h.backfill}
	if h.backfill.YouTube || h.backfill.Gemini {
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
		err = h.repo.StartYouTubeBackfill(r.Context(), h.backfill)
	case "pause":
		err = h.repo.PauseYouTubeBackfill(r.Context(), true)
	case "resume":
		err = h.repo.PauseYouTubeBackfill(r.Context(), false)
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
