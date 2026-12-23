package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/drywaters/learnd/internal/repository"
	"github.com/drywaters/learnd/internal/summarizer"
)

const tagBatchSize = 20

type VideoClassifier interface {
	ClassifyVideos(context.Context, []summarizer.Video) ([]string, error)
}

// TagImports handles one explicit request. Rendering or refreshing a report
// never starts another batch.
func (h *ReportHandler) TagImports(w http.ResponseWriter, r *http.Request) {
	today := h.now().In(h.loc)
	q := r.URL.Query()
	rng, err := parseReportRange(q, today)
	if err != nil || q.Get("start") == "" || q.Get("end") == "" {
		http.Error(w, "Choose a valid date range", http.StatusBadRequest)
		return
	}
	notice := h.tagBatch(r.Context(), rng)
	h.renderReport(w, r, rng, today, notice)
}

func (h *ReportHandler) tagBatch(ctx context.Context, rng reportRange) string {
	// Leave time for rendering under the server's 15 second write timeout.
	ctx, cancel := context.WithTimeout(ctx, 11*time.Second)
	defer cancel()
	batch, err := h.entryRepo.ReserveImports(ctx, rng.Start, rng.End, tagBatchSize)
	switch {
	case errors.Is(err, repository.ErrTagLimit):
		return "Tagging is cooling down or the daily limit has been reached. Try again later."
	case err != nil:
		slog.Error("could not reserve import tags", "error", err)
		return "Could not load videos for tagging."
	case len(batch) == 0:
		return "No eligible imports remain."
	}
	videos := make([]summarizer.Video, len(batch))
	for i, v := range batch {
		videos[i] = summarizer.Video{Title: v.Title, Summary: v.Summary}
	}
	tags, err := h.Classifier.ClassifyVideos(ctx, videos)
	if err != nil {
		// Provider errors may include private video text.
		slog.Warn("import classification failed")
		return "Gemini could not classify this batch. No tags changed. Wait at least 15 minutes before retrying."
	}
	count, err := h.entryRepo.ApplyImportTags(ctx, batch, tags)
	if err != nil {
		slog.Error("could not apply import tags", "error", err)
		return "Could not confirm the tag update. Check the report before retrying."
	}
	return fmt.Sprintf("Tagged %d of %d YouTube imports. Entries edited during classification are skipped.", count, len(batch))
}
