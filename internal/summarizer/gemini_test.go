package summarizer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"google.golang.org/genai"

	"github.com/drywaters/learnd/internal/model"
)

const testAPIKey = "test-api-key-123"

// newTestSummarizer returns a summarizer whose requests go to handler.
func newTestSummarizer(t *testing.T, handler http.HandlerFunc) *GeminiSummarizer {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	g, err := newGeminiSummarizer(context.Background(), testAPIKey, "test-model", srv.URL, nil)
	if err != nil {
		t.Fatalf("newGeminiSummarizer: %v", err)
	}
	return g
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func testInput() Input {
	return Input{Title: "Go testing", Description: "How to test Go code", SourceType: model.SourceTypeArticle, Tag: "go"}
}

func TestGeminiSummarizeResult(t *testing.T) {
	g := newTestSummarizer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{
			"promptFeedback":{"blockReason":"BLOCKED_REASON_UNSPECIFIED"},
			"candidates":[{"content":{"parts":[{"text":"  Hello "},{"text":"world\n"}]}}]
		}`)
	})

	res, err := g.Summarize(t.Context(), testInput())
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "Hello world" {
		t.Errorf("Text = %q, want Hello world", res.Text)
	}
	if res.Provider != "gemini" || res.Model != "test-model" || res.Version != geminiVersion {
		t.Errorf("metadata = %s/%s/%s, want gemini/test-model/%s", res.Provider, res.Model, res.Version, geminiVersion)
	}
	if res.GeneratedAt.IsZero() || res.GeneratedAt.Location() != time.UTC {
		t.Errorf("GeneratedAt = %v, want non-zero UTC time", res.GeneratedAt)
	}
}

func TestGeminiSummarizeResponseErrors(t *testing.T) {
	for _, tt := range []struct {
		name, body, wantErr string
	}{
		{"empty", `{}`, "no text generated"},
		{"whitespace", `{"candidates":[{"content":{"parts":[{"text":"  \n "}]}}]}`, "no text generated"},
		{"blocked prompt", `{"promptFeedback":{"blockReason":"SAFETY"}}`, "blocked: prompt: SAFETY"},
		{"blocked candidate", `{"candidates":[{"finishReason":"SAFETY"}]}`, "blocked: candidate: SAFETY"},
		{"recitation", `{"candidates":[{"finishReason":"RECITATION"}]}`, "blocked: candidate: RECITATION"},
		{"malformed JSON", `{"candidates":`, "gemini generation failed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := newTestSummarizer(t, func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, http.StatusOK, tt.body)
			})
			res, err := g.Summarize(t.Context(), testInput())
			if res != nil || err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Summarize = (%+v, %v), want nil and error containing %q", res, err, tt.wantErr)
			}
		})
	}
}

func TestGeminiSummarizeAPIErrors(t *testing.T) {
	for _, code := range []int{http.StatusBadRequest, http.StatusTooManyRequests, http.StatusInternalServerError} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			var calls atomic.Int32
			g := newTestSummarizer(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				writeJSON(w, code, fmt.Sprintf(`{"error":{"code":%d,"message":"failed"}}`, code))
			})
			res, err := g.Summarize(t.Context(), testInput())
			var apiErr genai.APIError
			if res != nil || !errors.As(err, &apiErr) || apiErr.Code != code {
				t.Errorf("Summarize = (%+v, %v), want nil and wrapped API error %d", res, err, code)
			}
			if calls.Load() != 1 {
				t.Errorf("server calls = %d, want 1", calls.Load())
			}
		})
	}
}

// The Gemini client retries 503 responses itself, so a transient outage is
// absorbed and a persistent one is bounded by the caller's context.
func TestGeminiSummarizeServiceUnavailable(t *testing.T) {
	const unavailable = `{"error":{"code":503,"message":"overloaded","status":"UNAVAILABLE"}}`

	t.Run("recovers after a transient 503", func(t *testing.T) {
		var calls atomic.Int32
		g := newTestSummarizer(t, func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				writeJSON(w, http.StatusServiceUnavailable, unavailable)
				return
			}
			writeJSON(w, http.StatusOK, `{"candidates":[{"content":{"parts":[{"text":"recovered"}]}}]}`)
		})

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		res, err := g.Summarize(ctx, testInput())
		if err != nil {
			t.Fatalf("Summarize: %v", err)
		}
		if res.Text != "recovered" {
			t.Errorf("Text = %q, want recovered", res.Text)
		}
		if calls.Load() != 2 {
			t.Errorf("server calls = %d, want 2", calls.Load())
		}
	})

	t.Run("persistent 503 stops at the context deadline", func(t *testing.T) {
		const deadline = 500 * time.Millisecond

		var calls atomic.Int32
		g := newTestSummarizer(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			writeJSON(w, http.StatusServiceUnavailable, unavailable)
		})

		ctx, cancel := context.WithTimeout(context.Background(), deadline)
		defer cancel()

		dl, _ := ctx.Deadline()
		res, err := g.Summarize(ctx, testInput())
		returnedAt := time.Now()
		if err == nil {
			t.Fatalf("expected error, got result %+v", res)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("error = %v, want context deadline exceeded", err)
		}
		if !strings.Contains(err.Error(), "gemini generation failed") {
			t.Errorf("error = %q, want gemini generation failed prefix", err)
		}
		// Measure against the context's own deadline so a delay between creating
		// the context and calling Summarize cannot skew the bounds. The deadline
		// cannot fire early, so returning sooner means the client gave up on the
		// 503 instead of retrying; the upper bound is generous to stay stable on
		// slow runners.
		const tolerance = 50 * time.Millisecond
		if early := dl.Sub(returnedAt); early > tolerance {
			t.Errorf("returned %v before the %v deadline, want retries until the deadline", early, deadline)
		}
		if late := returnedAt.Sub(dl); late > 10*time.Second {
			t.Errorf("returned %v after the %v deadline, want shortly after it", late, deadline)
		}
		// Backoff jitter makes the number of attempts nondeterministic, but at
		// least one request must have reached the server.
		if calls.Load() < 1 {
			t.Errorf("server calls = %d, want at least 1", calls.Load())
		}
	})
}

func TestGeminiSummarizeRequest(t *testing.T) {
	g := newTestSummarizer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/models/test-model:generateContent") {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("X-Goog-Api-Key") != testAPIKey {
			t.Error("missing or incorrect X-Goog-Api-Key header")
		}
		// A key in the URL could end up in logs and transport errors.
		if strings.Contains(r.URL.String(), testAPIKey) || strings.Contains(strings.ToLower(r.URL.RawQuery), "key=") {
			t.Error("API key leaked into URL")
		}

		var body struct {
			Contents []struct {
				Parts []struct{ Text string }
			}
			GenerationConfig struct {
				Temperature     float32
				MaxOutputTokens int
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		} else {
			if len(body.Contents) != 1 || len(body.Contents[0].Parts) != 1 ||
				!strings.Contains(body.Contents[0].Parts[0].Text, "Title: Go testing") {
				t.Errorf("expected a single prompt containing the title, got %+v", body.Contents)
			}
			if cfg := body.GenerationConfig; cfg.MaxOutputTokens != 150 || cfg.Temperature != 0.3 {
				t.Errorf("generation config = %+v, want 150 tokens and temperature 0.3", cfg)
			}
		}
		writeJSON(w, http.StatusOK, `{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`)
	})

	if _, err := g.Summarize(t.Context(), testInput()); err != nil {
		t.Fatal(err)
	}
}

func TestGeminiSummarizeTransportErrorOmitsAPIKey(t *testing.T) {
	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				return nil, syscall.ECONNREFUSED
			},
		},
	}
	g, err := newGeminiSummarizer(context.Background(), testAPIKey, "test-model", "http://gemini.invalid", client)
	if err != nil {
		t.Fatalf("newGeminiSummarizer: %v", err)
	}

	// Keep retries from masking the connection error with the context deadline.
	attempts := int32(1)
	g.config.HTTPOptions = &genai.HTTPOptions{
		RetryOptions: &genai.HTTPRetryOptions{Attempts: &attempts},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, err = g.Summarize(ctx, testInput())
	if !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("error = %v, want it to wrap a connection refusal", err)
	}
	if strings.Contains(err.Error(), testAPIKey) {
		t.Errorf("error leaks the API key: %v", err)
	}
}

func TestGeminiSummarizeTimeout(t *testing.T) {
	release := make(chan struct{})
	g := newTestSummarizer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	// Registered after the server cleanup, so it runs first and unblocks the handler.
	t.Cleanup(func() { close(release) })

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	start := time.Now()
	res, err := g.Summarize(ctx, testInput())
	if err == nil {
		t.Fatalf("expected timeout error, got result %+v", res)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v, want it to wrap context.DeadlineExceeded", err)
	}
	if !strings.Contains(err.Error(), "gemini generation failed") {
		t.Errorf("error = %q, want gemini generation failed prefix", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("Summarize took %v, want it to honour the context deadline", elapsed)
	}
}

func TestNewGeminiSummarizerWithModel(t *testing.T) {
	for _, tt := range []struct{ model, want string }{
		{"", geminiDefaultModel},
		{"   ", geminiDefaultModel},
		{"  gemini-custom\t", "gemini-custom"},
	} {
		g, err := NewGeminiSummarizerWithModel(t.Context(), testAPIKey, tt.model)
		if err != nil {
			t.Fatal(err)
		}
		if g.Model() != tt.want {
			t.Errorf("model for %q = %q, want %q", tt.model, g.Model(), tt.want)
		}
	}
}

func TestBuildPrompt(t *testing.T) {
	prompt := buildPrompt(testInput())
	for _, part := range []string{"Summarize this article", "Title: Go testing", "Description: How to test Go code", "Topics: go", "Summary:"} {
		if !strings.Contains(prompt, part) {
			t.Errorf("prompt missing %q:\n%s", part, prompt)
		}
	}

	minimal := buildPrompt(Input{SourceType: model.SourceTypePodcast})
	if !strings.Contains(minimal, "Summarize this podcast") || !strings.HasSuffix(minimal, "Summary:") {
		t.Errorf("unexpected prompt without optional fields: %q", minimal)
	}
	for _, label := range []string{"Title:", "Description:", "Topics:"} {
		if strings.Contains(minimal, label) {
			t.Errorf("prompt includes empty %q:\n%s", label, minimal)
		}
	}

	long := strings.Repeat("x", 1001)
	if got := buildPrompt(Input{Description: strings.Repeat("x", 999) + "🌐"}); !utf8.ValidString(got) {
		t.Error("prompt split a UTF-8 rune")
	}
	if !strings.Contains(buildPrompt(Input{Description: long}), "Description: "+long[:1000]+"...") {
		t.Error("expected description truncated to 1000 bytes with an ellipsis")
	}
}

func TestGeminiPreservesLimitWithTruncatedResponse(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		g := newTestSummarizer(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			writeJSON(w, status, `{"error":`)
		})
		_, err := g.Summarize(t.Context(), testInput())
		var apiErr genai.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != status {
			t.Fatalf("lost status %d: %v", status, err)
		}
	}
}
