package pages

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"
)

// renderPage renders a component to a string, failing the test on error.
func renderPage(t *testing.T, c templ.Component) string {
	t.Helper()
	var b strings.Builder
	if err := c.Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// assertRendered checks that body contains every want and none of the absent
// fragments.
func assertRendered(t *testing.T, body string, want, absent []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("missing %s in: %s", w, body)
		}
	}
	for _, a := range absent {
		if strings.Contains(body, a) {
			t.Errorf("unexpected %s in: %s", a, body)
		}
	}
}

func visitInChrome(t *testing.T, page, pattern string, handler http.HandlerFunc) string {
	t.Helper()
	if _, err := exec.LookPath("google-chrome"); err != nil {
		if os.Getenv("GITHUB_ACTIONS") == "true" {
			t.Fatal(err)
		}
		t.Skip("install google-chrome to test browser form submissions")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		// Keep the page from fetching external fonts.
		w.Header().Set("Content-Security-Policy", "connect-src 'self'; style-src 'self' 'unsafe-inline'")
		_, _ = io.WriteString(w, page)
	})
	mux.HandleFunc("GET /static/htmx.min.js", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "../../../static/htmx.min.js")
	})
	mux.HandleFunc(pattern, handler)
	server := httptest.NewServer(mux)
	defer server.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Give HTMX time to finish its asynchronous request before Chrome dumps the DOM and exits.
	cmd := exec.CommandContext(ctx, "google-chrome", // #nosec G204 -- only the local httptest server URL varies.
		"--headless", "--dump-dom", "--virtual-time-budget=5000", "--disable-background-networking", server.URL)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	dom, err := cmd.Output()
	if err != nil {
		t.Fatalf("headless Chrome: %v\n%s", err, stderr.String())
	}
	return string(dom)
}
