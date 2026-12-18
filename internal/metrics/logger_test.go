package metrics

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAccessLog(t *testing.T) {
	for _, tt := range []struct {
		code  int
		level string
	}{
		{0, "DEBUG"}, {204, "DEBUG"}, {404, "WARN"}, {500, "ERROR"},
	} {
		t.Run(tt.level+fmt.Sprint(tt.code), func(t *testing.T) {
			var buf bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
			t.Cleanup(func() { slog.SetDefault(previous) })
			req := httptest.NewRequest(http.MethodGet, "/health", nil)
			rec := httptest.NewRecorder()
			Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tt.code != 0 {
					w.WriteHeader(tt.code)
				}
			})).ServeHTTP(rec, req)
			for _, want := range []string{"level=" + tt.level, `msg="http request"`, "method=GET", "path=/health", fmt.Sprintf("status=%d", rec.Code)} {
				if !strings.Contains(buf.String(), want) {
					t.Errorf("expected %q in %q", want, buf.String())
				}
			}
		})
	}
}
