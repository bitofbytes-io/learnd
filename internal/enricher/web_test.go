package enricher

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/drywaters/learnd/internal/model"
	"golang.org/x/net/html"
)

func TestWebSourceType(t *testing.T) {
	for _, tt := range []struct {
		host, path, ogType string
		want               model.SourceType
		wantReadTime       bool
	}{
		{"www.youtube.com", "/watch", "", model.SourceTypeYouTube, false},
		{"notyoutube.com", "/watch", "", model.SourceTypeOther, true},
		{"podcasts.apple.com.example.org", "/", "", model.SourceTypeOther, true},
		{"open.spotify.com", "/episode/123", "article", model.SourceTypePodcast, false},
		{"open.spotify.com", "/track/123", "music.song", model.SourceTypeOther, true},
		{"example.org", "/post", "article", model.SourceTypeArticle, true},
		{"example.org", "/watch", "video.other", model.SourceTypeYouTube, false},
	} {
		u := &url.URL{Scheme: "https", Host: tt.host, Path: tt.path}
		markup := fmt.Sprintf(`<meta property="og:type" content=%q><p>Sample text</p>`, tt.ogType)
		doc, err := html.Parse(strings.NewReader(markup))
		if err != nil {
			t.Fatal(err)
		}
		got := webResult(doc, u, u)
		if got.SourceType != tt.want {
			t.Errorf("%s: SourceType = %q, want %q", u, got.SourceType, tt.want)
		}
		if tt.wantReadTime {
			if got.RuntimeSeconds == nil || *got.RuntimeSeconds != 60 {
				t.Errorf("%s: expected a 60-second reading estimate", u)
			}
		} else if got.RuntimeSeconds != nil {
			t.Errorf("%s: unexpected reading estimate of %d seconds", u, *got.RuntimeSeconds)
		}
	}
}

func TestEstimateReadingTimeSeconds(t *testing.T) {
	t.Parallel()

	minute := strings.Repeat("word ", readingWordsPerMinute)
	for _, tt := range []struct {
		name, markup string
		seconds      int
	}{
		{"prefers article", "<div>Other text</div><article>" + minute + "</article>", 60},
		{"ignores non-content", "<body><style>css</style><script>js</script><nav>menu</nav>", 0},
		{"rounds up", "<main>" + minute + "more</main>", 120},
	} {
		t.Run(tt.name, func(t *testing.T) {
			doc, err := html.Parse(strings.NewReader(tt.markup))
			if err != nil {
				t.Fatal(err)
			}
			if seconds := estimateReadingTimeSeconds(doc); seconds != tt.seconds {
				t.Fatalf("got %d seconds, want %d seconds", seconds, tt.seconds)
			}
		})
	}
}

func TestExtractMetadataCanonicalURL(t *testing.T) {
	tests := []struct {
		name    string
		pageURL string
		href    string
		want    string
	}{
		{"relative path", "https://www.example.com/articles/1?ref=x", "/articles/one", "https://www.example.com/articles/one"},
		{"absolute same host", "https://www.example.com/a", "https://www.example.com/b", "https://www.example.com/b"},
		{"sibling host same registrable domain", "https://www.example.com/a", "https://example.com/a", "https://example.com/a"},
		{"scheme-relative same host", "https://www.example.com/a", "//www.example.com/b", "https://www.example.com/b"},
		{"http to https upgrade", "http://www.example.com/a", "https://www.example.com/a", "https://www.example.com/a"},
		{"other domain", "https://www.example.com/a", "https://attacker.test/a", "https://www.example.com/a"},
		{"scheme-relative other domain", "https://www.example.com/a", "//attacker.test/a", "https://www.example.com/a"},
		{"shared public suffix", "https://alice.github.io/post", "https://bob.github.io/post", "https://alice.github.io/post"},
		{"javascript scheme", "https://www.example.com/a", "javascript:alert(1)", "https://www.example.com/a"},
		{"non-http scheme", "https://www.example.com/a", "ftp://www.example.com/a", "https://www.example.com/a"},
		{"userinfo", "https://www.example.com/a", "https://user:pass@www.example.com/a", "https://www.example.com/a"},
		{"unparseable", "https://www.example.com/a", "http://[::1", "https://www.example.com/a"},
		{"different IP host", "https://203.0.113.10/a", "https://203.0.113.11/a", "https://203.0.113.10/a"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pageURL, err := url.Parse(tt.pageURL)
			if err != nil {
				t.Fatal(err)
			}
			doc, err := html.Parse(strings.NewReader(fmt.Sprintf(
				`<html><head><title>Page</title><link rel="canonical" href=%q></head><body></body></html>`, tt.href)))
			if err != nil {
				t.Fatal(err)
			}
			result := &Result{CanonicalURL: pageURL.String()}

			extractMetadata(doc, pageURL, result)

			if result.CanonicalURL != tt.want {
				t.Fatalf("CanonicalURL = %q, want %q", result.CanonicalURL, tt.want)
			}
			if result.Title != "Page" {
				t.Fatalf("Title = %q, want %q", result.Title, "Page")
			}
		})
	}
}
