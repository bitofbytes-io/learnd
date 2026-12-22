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

	"github.com/drywaters/learnd/internal/model"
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
	YouTubeBackfillStatus(context.Context, model.YouTubeBackfill) (model.YouTubeBackfillStatus, error)
	StartYouTubeBackfill(context.Context, model.YouTubeBackfill) error
	PauseYouTubeBackfill(context.Context, bool, string) error
}

// YouTubeImportHandler previews or imports a user-uploaded Takeout archive.
type YouTubeImportHandler struct {
	repo     youtubeImportRepo
	key      []byte
	loc      *time.Location
	backfill model.YouTubeBackfill
}

func NewYouTubeImportHandler(repo youtubeImportRepo, apiToken string, loc *time.Location, backfill model.YouTubeBackfill) *YouTubeImportHandler {
	return &YouTubeImportHandler{repo: repo, key: []byte(apiToken), loc: loc, backfill: backfill}
}

func (h *YouTubeImportHandler) Page(w http.ResponseWriter, r *http.Request) {
	h.render(w, r, http.StatusOK, nil, "")
}

func (h *YouTubeImportHandler) Submit(w http.ResponseWriter, r *http.Request) {
	upload, err := h.readUpload(w, r)
	if err != nil {
		h.render(w, r, http.StatusUnprocessableEntity, nil, err.Error())
		return
	}
	history, proof := upload.history, upload.proof
	apply := upload.action == "apply"
	if apply {
		supplied, err := hex.DecodeString(upload.previewProof)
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
	if apply {
		w.Header().Set("HX-Trigger", "youtubeImported")
	}
	h.render(w, r, http.StatusOK, preview, "")
}

type youtubeUpload struct {
	history      takeout.History
	proof        []byte
	action       string
	previewProof string
}

func (h *YouTubeImportHandler) readUpload(w http.ResponseWriter, r *http.Request) (youtubeUpload, error) {
	const maxFormField = 128
	errSize := errors.New("the HTML file must be 32 MiB or smaller")
	errForm := errors.New("choose one Takeout watch-history.html file")
	errRead := errors.New("could not read the Takeout HTML file")
	var upload youtubeUpload

	// Bound the complete request, including its headers and fields, then stream
	// the archive directly into the parser. No copy of the upload is retained.
	r.Body = http.MaxBytesReader(w, r.Body, maxTakeoutUpload+(64<<10))
	reader, err := r.MultipartReader()
	if err != nil {
		return youtubeUpload{}, errForm
	}
	seen := make(map[string]bool, 3)
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var sizeErr *http.MaxBytesError
			if errors.As(err, &sizeErr) {
				return youtubeUpload{}, errSize
			}
			return youtubeUpload{}, errRead
		}
		name := part.FormName()
		if seen[name] {
			return youtubeUpload{}, errForm
		}
		seen[name] = true
		switch name {
		case "history":
			if part.FileName() == "" {
				return youtubeUpload{}, errForm
			}
			sum := h.previewMAC()
			archive := &io.LimitedReader{R: io.TeeReader(part, sum), N: maxTakeoutUpload + 1}
			history, parseErr := takeout.ParseYouTubeHistory(archive)
			// Hash trailing bytes too so the proof binds to the complete file.
			_, readErr := io.Copy(io.Discard, archive)
			var sizeErr *http.MaxBytesError
			if archive.N == 0 || errors.As(parseErr, &sizeErr) || errors.As(readErr, &sizeErr) {
				return youtubeUpload{}, errSize
			}
			if readErr != nil {
				return youtubeUpload{}, errRead
			}
			if parseErr != nil {
				return youtubeUpload{}, parseErr
			}
			upload.history, upload.proof = history, sum.Sum(nil)
		case "action", "preview_proof":
			value, err := io.ReadAll(io.LimitReader(part, maxFormField+1))
			if err != nil || len(value) > maxFormField || part.FileName() != "" {
				return youtubeUpload{}, errForm
			}
			if name == "action" {
				upload.action = string(value)
			} else {
				upload.previewProof = string(value)
			}
		default:
			return youtubeUpload{}, errForm
		}
	}
	if !seen["history"] || (upload.action != "" && upload.action != "preview" && upload.action != "apply") {
		return youtubeUpload{}, errForm
	}
	return upload, nil
}

func (h *YouTubeImportHandler) render(w http.ResponseWriter, r *http.Request, status int, result *pages.YouTubeImportResult, msg string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	page := pages.YouTubeImportPanel(result, msg)
	if r.Header.Get("HX-Request") != "true" || r.Header.Get("HX-Target") != "youtube-import-result" {
		page = pages.YouTubeImportPage(result, msg, h.backfillView(r))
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
