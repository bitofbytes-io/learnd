package enricher

import (
	"cmp"
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/drywaters/learnd/internal/model"
	"golang.org/x/net/html"
	"golang.org/x/net/publicsuffix"
)

const readingWordsPerMinute = 200

// WebEnricher extracts metadata from generic web pages
type WebEnricher struct {
	client *http.Client
}

// NewWebEnricher creates a new web enricher
func NewWebEnricher() *WebEnricher {
	return &WebEnricher{
		client: newSafeHTTPClient(15 * time.Second),
	}
}

func (e *WebEnricher) CanHandle(_ string) bool { return true }

func (e *WebEnricher) Enrich(ctx context.Context, rawURL string) (*Result, error) {
	parsedURL, err := validateFetchURL(ctx, rawURL)
	if err != nil {
		return nil, err
	}

	doc, pageURL, err := fetchHTML(ctx, e.client, parsedURL, http.Header{
		"User-Agent": {"Mozilla/5.0 (compatible; Learnd/1.0)"},
	})
	if err != nil {
		return nil, err
	}
	return webResult(doc, parsedURL, pageURL), nil
}

func webResult(doc *html.Node, sourceURL, pageURL *url.URL) *Result {
	result := &Result{
		CanonicalURL: pageURL.String(), // Follow redirects
		Domain:       sourceURL.Hostname(),
		Metadata:     make(map[string]interface{}),
	}

	extractMetadata(doc, pageURL, result)
	ogType, _ := result.Metadata["og_type"].(string)
	result.SourceType = classifySourceType(sourceURL, ogType)

	if result.RuntimeSeconds == nil && shouldEstimateReadTime(result.SourceType) {
		seconds, words := estimateReadingTimeSeconds(doc)
		if seconds > 0 {
			result.RuntimeSeconds = &seconds
			result.Metadata["read_time_seconds"] = seconds
			result.Metadata["word_count"] = words
		}
	}

	return result
}

// extractMetadata walks the HTML tree and extracts title, description, etc.
// pageURL is the final fetched URL, used to resolve and vet the canonical link.
func extractMetadata(doc *html.Node, pageURL *url.URL, result *Result) {
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		switch n.Data {
		case "title":
			if n.FirstChild != nil && result.Title == "" {
				result.Title = strings.TrimSpace(n.FirstChild.Data)
			}
		case "meta":
			name, property, content := extractMeta(n, result)
			if property == "og:type" {
				result.Metadata["og_type"] = content
			}
			if name == "description" && result.Description == "" {
				result.Description = content
			}
		case "link":
			var rel, href string
			for _, attr := range n.Attr {
				switch attr.Key {
				case "rel":
					rel = attr.Val
				case "href":
					href = attr.Val
				}
			}
			if rel == "canonical" && href != "" {
				if canonical := resolveCanonicalURL(pageURL, href); canonical != "" {
					result.CanonicalURL = canonical
				}
			}
		}
	}
}

// resolveCanonicalURL resolves a <link rel=canonical> href against the fetched
// page URL. The canonical URL keys the shared summary cache, so it is accepted
// only as an absolute http(s) URL on the page's own registrable domain;
// anything else returns "" and the fetched URL is kept.
func resolveCanonicalURL(pageURL *url.URL, href string) string {
	if pageURL == nil {
		return ""
	}
	ref, err := url.Parse(strings.TrimSpace(href))
	if err != nil {
		return ""
	}
	resolved := pageURL.ResolveReference(ref)
	if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return ""
	}
	if resolved.User != nil || resolved.Hostname() == "" {
		return ""
	}
	if !sameRegistrableDomain(pageURL.Hostname(), resolved.Hostname()) {
		return ""
	}
	return resolved.String()
}

func sameRegistrableDomain(a, b string) bool {
	a = strings.ToLower(strings.TrimSuffix(a, "."))
	b = strings.ToLower(strings.TrimSuffix(b, "."))
	if a == b {
		return true
	}
	if net.ParseIP(a) != nil || net.ParseIP(b) != nil {
		return false
	}
	domainA, errA := publicsuffix.EffectiveTLDPlusOne(a)
	domainB, errB := publicsuffix.EffectiveTLDPlusOne(b)
	return errA == nil && errB == nil && domainA == domainB
}

func shouldEstimateReadTime(sourceType model.SourceType) bool {
	switch sourceType {
	case model.SourceTypeArticle, model.SourceTypeDoc, model.SourceTypeOther:
		return true
	default:
		return false
	}
}

func estimateReadingTimeSeconds(doc *html.Node) (int, int) {
	root := findPrimaryContentNode(doc)
	words := countWords(root)
	if words == 0 {
		return 0, 0
	}

	minutes := (words + readingWordsPerMinute - 1) / readingWordsPerMinute
	return minutes * 60, words
}

func findPrimaryContentNode(doc *html.Node) *html.Node {
	if doc == nil {
		return nil
	}

	var main, body *html.Node
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		switch n.Data {
		case "article":
			return n
		case "main":
			if main == nil {
				main = n
			}
		case "body":
			body = n
		}
	}
	return cmp.Or(main, body, doc)
}

func countWords(n *html.Node) int {
	if n == nil {
		return 0
	}

	if n.Type == html.ElementNode {
		switch n.Data {
		case "script", "style", "noscript", "svg", "canvas", "head", "nav", "footer", "aside":
			return 0
		}
	}

	if n.Type == html.TextNode {
		return len(strings.Fields(n.Data))
	}

	total := 0
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		total += countWords(c)
	}
	return total
}

// classifySourceType checks known platforms before falling back to og:type.
func classifySourceType(sourceURL *url.URL, ogType string) model.SourceType {
	domain := strings.ToLower(sourceURL.Hostname())
	onDomain := func(host string) bool { return domain == host || strings.HasSuffix(domain, "."+host) }

	switch {
	case onDomain("youtube.com") || onDomain("youtu.be"):
		return model.SourceTypeYouTube
	case onDomain("podcasts.apple.com"), onDomain("spotify.com") && strings.HasPrefix(sourceURL.Path, "/episode/"):
		return model.SourceTypePodcast
	case onDomain("medium.com") || onDomain("dev.to") ||
		strings.Contains(domain, "blog") || onDomain("substack.com"):
		return model.SourceTypeArticle
	case strings.Contains(domain, "docs.") || strings.Contains(domain, "documentation") ||
		onDomain("pkg.go.dev") || strings.Contains(domain, "developer."):
		return model.SourceTypeDoc
	}

	// Check og:type
	switch ogType {
	case "article":
		return model.SourceTypeArticle
	case "video", "video.other":
		return model.SourceTypeYouTube
	}

	return model.SourceTypeOther
}
