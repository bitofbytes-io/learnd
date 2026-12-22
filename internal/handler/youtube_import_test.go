package handler

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/drywaters/learnd/internal/model"
)

func TestYouTubeUploadRejectsInvalidMultipartBeforeRepository(t *testing.T) {
	h := NewYouTubeImportHandler(nil, "synthetic", time.UTC, model.YouTubeBackfill{})
	const synthetic = `<div class="outer-cell"><div class="content-cell">Watched <a href="https://youtu.be/TestVideo_1">Synthetic</a><br>Dec 16, 2026, 10:04:01 AM EST</div></div>`
	for _, tt := range []struct {
		name     string
		fields   [][2]string
		fileSize int64
		want     string
	}{
		{"duplicate action", [][2]string{{"action", "preview"}, {"action", "apply"}}, 0, "choose one Takeout"},
		{"oversized proof", [][2]string{{"preview_proof", strings.Repeat("x", 129)}}, 0, "choose one Takeout"},
		{"unknown part", [][2]string{{"unknown", "irrelevant"}}, 0, "choose one Takeout"},
		{"invalid action", [][2]string{{"action", "not-a-mode"}}, 0, "choose one Takeout"},
		{"oversized file", nil, maxTakeoutUpload + 1, "32 MiB or smaller"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var headers bytes.Buffer
			mp := multipart.NewWriter(&headers)
			for _, field := range tt.fields {
				if err := mp.WriteField(field[0], field[1]); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := mp.CreateFormFile("history", "watch-history.html"); err != nil {
				t.Fatal(err)
			}
			body := io.MultiReader(bytes.NewReader(headers.Bytes()), strings.NewReader(synthetic),
				io.LimitReader(repeatingByte(' '), tt.fileSize), strings.NewReader("\r\n--"+mp.Boundary()+"--\r\n"))
			req := httptest.NewRequest(http.MethodPost, "/imports/youtube", body)
			req.Header.Set("Content-Type", mp.FormDataContentType())
			rec := httptest.NewRecorder()
			h.Submit(rec, req)
			if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), tt.want) {
				t.Fatalf("got %d %s, want 422 with %q", rec.Code, rec.Body.String(), tt.want)
			}
		})
	}
}

type repeatingByte byte

func (r repeatingByte) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(r)
	}
	return len(p), nil
}
