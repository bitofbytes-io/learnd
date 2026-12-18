package handler

import (
	"net/url"
	"testing"

	"github.com/drywaters/learnd/internal/model"
)

func checkParsed[T comparable](t *testing.T, parser, input string, got, want *T) {
	t.Helper()
	switch {
	case got == nil && want != nil:
		t.Errorf("%s(%q) = nil, want %v", parser, input, *want)
	case got != nil && want == nil:
		t.Errorf("%s(%q) = %v, want nil", parser, input, *got)
	case got != nil && want != nil && *got != *want:
		t.Errorf("%s(%q) = %v, want %v", parser, input, *got, *want)
	}
}

func TestParseTag(t *testing.T) {
	for _, tt := range []struct {
		input   string
		want    *string
		wantErr bool
	}{
		{"", nil, false},
		{"golang", new("golang"), false},
		{"GoLang", new("golang"), false},
		{"machine-learning", new("machine-learning"), false},
		{"  ai  ", new("ai"), false},
		{"ai,tech", nil, true},
		{"hello world", nil, true},
	} {
		got, err := parseTag(tt.input)
		if (err != nil) != tt.wantErr {
			t.Errorf("parseTag(%q) error = %v, want error = %t", tt.input, err, tt.wantErr)
		}
		checkParsed(t, "parseTag", tt.input, got, tt.want)
	}
}

func TestOptionalNumber(t *testing.T) {
	for _, tt := range []struct {
		raw     string
		scale   int
		want    *int
		invalid bool
	}{
		{"", 1, nil, false}, {"5", 60, new(300), false}, {"35791394", 60, new(2147483640), false},
		{"2147483647", 1, new(2147483647), false},
		{"35791395", 60, nil, true}, {"2147483648", 1, nil, true},
		{"abc", 1, nil, true}, {"0", 60, nil, true}, {"-1", 1, nil, true},
	} {
		got, err := optionalNumber(url.Values{"n": {tt.raw}}, "n", tt.scale)
		if !got.Set || (err != nil) != tt.invalid {
			t.Errorf("parse %q: got %+v, %v", tt.raw, got, err)
		}
		checkParsed(t, "optionalNumber", tt.raw, got.Value, tt.want)
	}
}

func TestParseOptionalString(t *testing.T) {
	for _, tt := range []struct {
		input string
		want  *string
	}{
		{"", nil},
		{" \t \n", nil},
		{"These are my notes", new("These are my notes")},
		{"  Some notes here  ", new("Some notes here")},
		{"Notes with   multiple   spaces", new("Notes with   multiple   spaces")},
		{"a", new("a")},
	} {
		checkParsed(t, "parseOptionalString", tt.input, parseOptionalString(tt.input), tt.want)
	}
}

func TestParseSourceType(t *testing.T) {
	for _, tt := range []struct {
		input string
		want  *model.SourceType
	}{
		{"youtube", new(model.SourceTypeYouTube)},
		{"podcast", new(model.SourceTypePodcast)},
		{"article", new(model.SourceTypeArticle)},
		{"doc", new(model.SourceTypeDoc)},
		{"other", new(model.SourceTypeOther)},
		{"YouTube", new(model.SourceTypeYouTube)},
		{"  article  ", new(model.SourceTypeArticle)},
		{"", nil},
		{"   ", nil},
		{"video", nil},
	} {
		checkParsed(t, "parseSourceType", tt.input, parseSourceType(tt.input), tt.want)
	}
}
