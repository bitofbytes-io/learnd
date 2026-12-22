package summarizer

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/textutil"
	"google.golang.org/genai"
)

const (
	geminiProvider      = "gemini"
	geminiDefaultModel  = "gemini-3.1-flash-lite"
	geminiVersion       = "1.0.0"
	geminiAPIVersion    = "v1beta"
	geminiRetryAttempts = 5
)

// GeminiSummarizer implements Summarizer using Google's Gemini API
type GeminiSummarizer struct {
	client    *genai.Client
	config    *genai.GenerateContentConfig
	modelName string
}

// NewGeminiSummarizerWithModel creates a new Gemini summarizer using the given model.
func NewGeminiSummarizerWithModel(ctx context.Context, apiKey, modelName string) (*GeminiSummarizer, error) {
	return newGeminiSummarizer(ctx, apiKey, modelName, "", nil)
}

// The SDK can lose the HTTP status if the error body is truncated or
// malformed. For denials, use the status alone and omit the response body.
type geminiTransport struct{ http.RoundTripper }

func (t geminiTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(req)
	if err == nil && (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests) {
		_ = resp.Body.Close()
		resp.Body = http.NoBody
		resp.ContentLength = 0
	}
	return resp, err
}

// newGeminiSummarizer builds the summarizer. Tests can override the base URL
// and HTTP client. The x-goog-api-key header keeps the API key out of URLs
// and transport errors.
func newGeminiSummarizer(ctx context.Context, apiKey, modelName, baseURL string, httpClient *http.Client) (*GeminiSummarizer, error) {
	transport := http.DefaultTransport
	if httpClient == nil {
		httpClient = &http.Client{}
	} else {
		cloned := *httpClient
		httpClient = &cloned
		if httpClient.Transport != nil {
			transport = httpClient.Transport
		}
	}
	httpClient.Transport = geminiTransport{transport}

	// Only 503 is retried, with the SDK's backoff; the caller's context bounds
	// the total wait.
	attempts := int32(geminiRetryAttempts)
	client, err := genai.NewClient(ctx, &genai.ClientConfig{
		APIKey:     apiKey,
		Backend:    genai.BackendGeminiAPI,
		HTTPClient: httpClient,
		HTTPOptions: genai.HTTPOptions{
			BaseURL:    baseURL,
			APIVersion: geminiAPIVersion,
			RetryOptions: &genai.HTTPRetryOptions{
				Attempts:        &attempts,
				HTTPStatusCodes: []int32{http.StatusServiceUnavailable},
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create Gemini client: %w", err)
	}

	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		modelName = geminiDefaultModel
	}

	// Configure for concise summaries
	temp := float32(0.3)

	return &GeminiSummarizer{
		client: client,
		config: &genai.GenerateContentConfig{
			Temperature:     &temp,
			MaxOutputTokens: 150,
		},
		modelName: modelName,
	}, nil
}

func (g *GeminiSummarizer) Model() string { return g.modelName }

func (g *GeminiSummarizer) Summarize(ctx context.Context, input Input) (*model.Summary, error) {
	prompt := buildPrompt(input)

	resp, err := g.client.Models.GenerateContent(ctx, g.modelName, genai.Text(prompt), g.config)
	if err != nil {
		return nil, fmt.Errorf("gemini generation failed: %w", err)
	}
	if err := blockedError(resp); err != nil {
		return nil, err
	}

	text := extractText(resp)
	if text == "" {
		return nil, fmt.Errorf("no text generated")
	}

	return &model.Summary{
		Text:        text,
		Provider:    geminiProvider,
		Model:       g.Model(),
		Version:     geminiVersion,
		GeneratedAt: time.Now().UTC(),
	}, nil
}

func GeminiLimited(err error) bool {
	var apiErr genai.APIError
	return errors.As(err, &apiErr) && (apiErr.Code == http.StatusTooManyRequests || apiErr.Code == http.StatusForbidden)
}

func buildPrompt(input Input) string {
	var sb strings.Builder

	sb.WriteString("Summarize this ")
	sb.WriteString(string(input.SourceType))
	sb.WriteString(" in 1-2 concise sentences for a learning log. ")
	sb.WriteString("Focus on the key takeaway or main topic. Be direct and informative.\n\n")

	if input.Title != "" {
		sb.WriteString("Title: ")
		sb.WriteString(input.Title)
		sb.WriteString("\n\n")
	}

	if input.Description != "" {
		// Limit description to avoid token limits
		desc := input.Description
		if len(desc) > 1000 {
			desc = textutil.Prefix(desc, 1000) + "..."
		}
		sb.WriteString("Description: ")
		sb.WriteString(desc)
		sb.WriteString("\n\n")
	}

	if input.Tag != "" {
		sb.WriteString("Topics: ")
		sb.WriteString(input.Tag)
		sb.WriteString("\n\n")
	}

	sb.WriteString("Summary:")

	return sb.String()
}

// blockedError reports a prompt or candidate that Gemini blocked, which would
// otherwise surface as an empty response.
func blockedError(resp *genai.GenerateContentResponse) error {
	if resp == nil {
		return nil
	}
	if fb := resp.PromptFeedback; fb != nil && fb.BlockReason != "" && fb.BlockReason != genai.BlockedReasonUnspecified {
		return fmt.Errorf("blocked: prompt: %s", fb.BlockReason)
	}
	for _, c := range resp.Candidates {
		if c != nil && (c.FinishReason == genai.FinishReasonSafety || c.FinishReason == genai.FinishReasonRecitation) {
			return fmt.Errorf("blocked: candidate: %s", c.FinishReason)
		}
	}
	return nil
}

func extractText(resp *genai.GenerateContentResponse) string {
	if resp == nil {
		return ""
	}
	return strings.TrimSpace(resp.Text())
}
