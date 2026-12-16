package handler

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/drywaters/learnd/internal/repository"
	"github.com/drywaters/learnd/internal/takeout"
	"github.com/drywaters/learnd/internal/ui/pages"
)

const (
	maxTakeoutUpload = 32 << 20
	previewRows      = 20
)

type youtubeImportRepo interface {
	ImportYouTubeHistory(context.Context, []takeout.Event, bool) (repository.TakeoutResult, error)
}

// YouTubeImportHandler previews or imports a user-uploaded Takeout archive.
type YouTubeImportHandler struct {
	repo youtubeImportRepo
	key  []byte
	loc  *time.Location
}

func NewYouTubeImportHandler(repo youtubeImportRepo, apiToken string, loc *time.Location) *YouTubeImportHandler {
	return &YouTubeImportHandler{repo: repo, key: []byte(apiToken), loc: loc}
}

func (h *YouTubeImportHandler) Page(w http.ResponseWriter, r *http.Request) {
	h.render(w, r, http.StatusOK, nil, "")
}

func (h *YouTubeImportHandler) Submit(w http.ResponseWriter, r *http.Request) {
	// Bound the whole request and keep the HTML in memory, not on disk.
	r.Body = http.MaxBytesReader(w, r.Body, maxTakeoutUpload+(1<<20))
	if err := r.ParseMultipartForm(maxTakeoutUpload + (1 << 20)); err != nil {
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			h.render(w, r, http.StatusUnprocessableEntity, nil, "The HTML file must be 32 MiB or smaller.")
			return
		}
		h.render(w, r, http.StatusUnprocessableEntity, nil, "Choose your Takeout watch-history.html file.")
		return
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()
	file, _, err := r.FormFile("history")
	if err != nil {
		h.render(w, r, http.StatusUnprocessableEntity, nil, "Choose your Takeout watch-history.html file.")
		return
	}
	defer func() { _ = file.Close() }()
	sum := h.previewMAC()
	archive := &io.LimitedReader{R: io.TeeReader(file, sum), N: maxTakeoutUpload + 1}
	history, err := takeout.ParseYouTubeHistory(archive)
	// Consume any trailing bytes so the proof binds to the whole archive,
	// not just the bytes the parser used.
	_, readErr := io.Copy(io.Discard, archive)
	if archive.N <= 0 {
		h.render(w, r, http.StatusUnprocessableEntity, nil, "The HTML file must be 32 MiB or smaller.")
		return
	}
	if readErr != nil {
		h.render(w, r, http.StatusUnprocessableEntity, nil, "Could not read the Takeout HTML file.")
		return
	}
	if err != nil {
		h.render(w, r, http.StatusUnprocessableEntity, nil, err.Error())
		return
	}

	apply := r.PostForm.Get("action") == "apply"
	proof := sum.Sum(nil)
	if apply {
		supplied, err := hex.DecodeString(r.PostForm.Get("preview_proof"))
		if err != nil || !hmac.Equal(proof, supplied) {
			h.render(w, r, http.StatusUnprocessableEntity, nil,
				"Preview this same file before importing it. No entries were added.")
			return
		}
	}
	result, err := h.repo.ImportYouTubeHistory(r.Context(), history.Events, apply)
	if err != nil {
		// No archive contents, titles, URLs, or timestamps should enter logs.
		slog.Error("watch history database operation failed", "handler", "YouTubeImport", "apply", apply)
		msg := "Could not preview your import. No entries were added."
		if apply {
			msg = "Could not confirm the import. Preview the same file to check which entries are already saved."
		}
		// 422 also lets HTMX show the actionable error inline.
		h.render(w, r, http.StatusUnprocessableEntity, nil, msg)
		return
	}

	preview := &pages.YouTubeImportResult{
		Applied: apply, New: result.New, Duplicates: result.Duplicates, Skipped: len(history.Issues),
		Events:   history.Events[:min(previewRows, len(history.Events))],
		Issues:   history.Issues[:min(previewRows, len(history.Issues))],
		Location: h.loc,
	}
	reasons := make(map[string]int)
	for _, issue := range history.Issues {
		reasons[issue.Reason]++
	}
	for reason, count := range reasons {
		preview.SkipCounts = append(preview.SkipCounts, pages.SkipCount{Reason: reason, Count: count})
	}
	slices.SortFunc(preview.SkipCounts, func(a, b pages.SkipCount) int {
		return strings.Compare(a.Reason, b.Reason)
	})
	if !apply && result.New > 0 {
		preview.Proof = hex.EncodeToString(proof)
	}
	h.render(w, r, http.StatusOK, preview, "")
}

func (h *YouTubeImportHandler) render(w http.ResponseWriter, r *http.Request, status int, result *pages.YouTubeImportResult, msg string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	page := pages.YouTubeImportPage(result, msg)
	if r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-Target") == "youtube-import-result" {
		page = pages.YouTubeImportPanel(result, msg)
	}
	if err := page.Render(r.Context(), w); err != nil {
		slog.Warn("watch history page render stopped")
	}
}

func (h *YouTubeImportHandler) previewMAC() hash.Hash {
	mac := hmac.New(sha256.New, h.key)
	_, _ = io.WriteString(mac, "learnd:youtube-takeout-preview:v1\x00")
	return mac
}
