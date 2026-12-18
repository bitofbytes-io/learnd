package enricher

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/drywaters/learnd/internal/model"
	"golang.org/x/net/html"
)

var (
	// Apple Podcasts URL patterns
	podcastIDPattern = regexp.MustCompile(`/id(\d+)`)
	episodeIDPattern = regexp.MustCompile(`[?&]i=(\d+)`)
)

// PodcastEnricher extracts metadata from Apple Podcasts URLs
type PodcastEnricher struct {
	client *http.Client
}

// NewPodcastEnricher creates a new podcast enricher
func NewPodcastEnricher() *PodcastEnricher {
	return &PodcastEnricher{
		client: newSafeHTTPClient(15*time.Second, "podcasts.apple.com"),
	}
}

func (e *PodcastEnricher) CanHandle(rawURL string) bool {
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	return strings.EqualFold(parsedURL.Hostname(), "podcasts.apple.com")
}

func (e *PodcastEnricher) Enrich(ctx context.Context, rawURL string) (*Result, error) {
	parsedURL, err := validateFetchURL(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(parsedURL.Hostname(), "podcasts.apple.com") {
		return nil, fmt.Errorf("unsupported host: %s", parsedURL.Hostname())
	}

	// Extract podcast and episode IDs
	podcastID := ""
	if matches := podcastIDPattern.FindStringSubmatch(rawURL); len(matches) > 1 {
		podcastID = matches[1]
	}

	episodeID := ""
	if matches := episodeIDPattern.FindStringSubmatch(rawURL); len(matches) > 1 {
		episodeID = matches[1]
	}

	doc, pageURL, err := fetchHTML(ctx, e.client, parsedURL, http.Header{
		"User-Agent":      {"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36"},
		"Accept-Language": {"en-US,en;q=0.9"},
	})
	if err != nil {
		return nil, err
	}

	result := &Result{
		CanonicalURL: pageURL.String(),
		Domain:       parsedURL.Hostname(),
		SourceType:   model.SourceTypePodcast,
		Metadata: map[string]any{
			"podcast_id": podcastID,
			"episode_id": episodeID,
		},
	}

	// Extract metadata from HTML
	extractPodcastMetadata(doc, result)
	if result.RuntimeSeconds == nil {
		slog.Debug("podcast duration not found", "podcast_id", podcastID)
	}

	return result, nil
}

// extractPodcastMetadata extracts podcast-specific metadata from HTML
func extractPodcastMetadata(doc *html.Node, result *Result) {
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		switch n.Data {
		case "meta":
			name, property, content := extractMeta(n, result)
			switch property {
			case "music:duration":
				// Require the whole value to be a positive integer so malformed
				// metadata cannot suppress a valid JSON-LD duration below.
				if seconds := positiveSeconds(content); seconds > 0 {
					result.RuntimeSeconds = &seconds
				}
			case "music:release_date":
				if t, err := time.Parse("2006-01-02", content); err == nil {
					result.PublishedAt = &t
				}
			}
			if name == "apple:title" && result.Title == "" {
				result.Title = content
			}
			if name == "apple:description" && result.Description == "" {
				result.Description = content
			}
		case "script":
			if result.RuntimeSeconds != nil {
				continue
			}
			var scriptType string
			for _, attr := range n.Attr {
				if attr.Key == "type" {
					scriptType = attr.Val
					break
				}
			}
			if scriptType == "application/ld+json" {
				if seconds := parseJSONLDDuration(nodeText(n)); seconds > 0 {
					result.RuntimeSeconds = &seconds
				}
			}
		}
	}
}

func nodeText(n *html.Node) string {
	if n == nil {
		return ""
	}
	var builder strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			builder.WriteString(c.Data)
		}
	}
	return builder.String()
}

func parseJSONLDDuration(content string) int {
	content = strings.TrimSpace(content)
	if content == "" {
		return 0
	}

	var data any
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.UseNumber()
	if err := decoder.Decode(&data); err != nil {
		return 0
	}

	return findDurationSeconds(data)
}

func findDurationSeconds(data any) int {
	switch value := data.(type) {
	case map[string]any:
		if seconds := parseDurationValue(value["duration"]); seconds > 0 {
			return seconds
		}
		for _, child := range value {
			if seconds := findDurationSeconds(child); seconds > 0 {
				return seconds
			}
		}
	case []any:
		for _, child := range value {
			if seconds := findDurationSeconds(child); seconds > 0 {
				return seconds
			}
		}
	}

	return 0
}

func parseDurationValue(value any) int {
	switch duration := value.(type) {
	case string:
		return parseDuration(duration)
	case json.Number:
		return positiveSeconds(duration.String())
	case map[string]any:
		for _, key := range []string{"value", "@value"} {
			if seconds := parseDurationValue(duration[key]); seconds > 0 {
				return seconds
			}
		}
	}
	return 0
}
