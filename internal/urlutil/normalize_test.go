package urlutil

import "testing"

func TestSourceURLs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "strips tracking params and fragment",
			raw:  "https://Example.com/Path/?utm_source=newsletter&utm_medium=email#section",
			want: "https://example.com/Path",
		},
		{
			name: "preserves meaningful query params",
			raw:  "https://example.com/watch?v=abc&utm_source=foo",
			want: "https://example.com/watch?v=abc",
		},
		{
			name: "removes default http port and trims slash",
			raw:  "http://example.com:80/path/",
			want: "http://example.com/path",
		},
		{
			name: "removes default https port",
			raw:  "https://example.com:443/path",
			want: "https://example.com/path",
		},
		{
			name: "normalizes root path",
			raw:  "https://example.com",
			want: "https://example.com/",
		},
		{
			name: "preserves public ipv6 literal brackets",
			raw:  "https://[2001:4860:4860::8888]/watch/?utm_source=newsletter",
			want: "https://[2001:4860:4860::8888]/watch",
		},
		{
			name: "preserves public ipv6 literal with nonstandard port",
			raw:  "https://[2001:4860:4860::8888]:8443/watch",
			want: "https://[2001:4860:4860::8888]:8443/watch",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, got, err := SourceURLs(tt.raw)
			if err != nil {
				t.Fatalf("SourceURLs returned error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("SourceURLs = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestValidateSourceURLRejectsUnsafeURLs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		raw  string
	}{
		{name: "relative", raw: "example.com/path"},
		{name: "unsafe scheme", raw: "javascript://example.com/%0aalert(1)"},
		{name: "userinfo", raw: "https://user:pass@example.com/path"}, // #nosec G101 -- synthetic URL credential rejection fixture.
		{name: "localhost", raw: "http://localhost:8080/path"},
		{name: "private ip", raw: "http://192.168.1.10/path"},
		{name: "zoned ipv6", raw: "https://[2001:4860:4860::8888%25eth0]/"},
		{name: "zoned ipv6 with port", raw: "https://[fe80::1%25en0]:9443/"},
		{name: "reserved ip", raw: "http://203.0.113.10/path"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got, err := ValidateSourceURL(tt.raw); err == nil {
				t.Fatalf("ValidateSourceURL(%q) = %q, want error", tt.raw, got)
			}
		})
	}
}
