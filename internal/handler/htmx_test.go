package handler

import (
	"testing"
)

func TestSanitizeReturnTo(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "empty defaults home", raw: "", want: "/"},
		{name: "local dashboard page", raw: "/?page=2", want: "/?page=2"},
		{name: "dashboard filters kept", raw: "/?page=2&q=go+%26+rust&tag=ai&type=doc", want: "/?page=2&q=go+%26+rust&tag=ai&type=doc"},
		{name: "relative path rejected", raw: "dashboard", want: "/"},
		{name: "absolute url rejected", raw: "https://evil.test/phish", want: "/"},
		{name: "encoded slash rejected", raw: "/%2fevil.example", want: "/"},
		{name: "encoded backslash rejected", raw: "/%5Cevil.example", want: "/"},
		{name: "triple slash rejected", raw: "///evil.example", want: "/"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sanitizeReturnTo(tt.raw); got != tt.want {
				t.Fatalf("sanitizeReturnTo(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

func TestEntryEditURL(t *testing.T) {
	if got := entryEditURL("abc", "/?page=2"); got != "/entries/abc/edit?return_to=%2F%3Fpage%3D2" {
		t.Fatalf("entryEditURL() = %q", got)
	}
	if got := entryEditURL("abc", "/"); got != "/entries/abc/edit" {
		t.Fatalf("entryEditURL() home = %q", got)
	}
}
