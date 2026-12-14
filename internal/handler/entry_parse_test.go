package handler

import (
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
		{"golang", strPtr("golang"), false},
		{"GoLang", strPtr("golang"), false},
		{"machine-learning", strPtr("machine-learning"), false},
		{"  ai  ", strPtr("ai"), false},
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

func TestParseTimeSpentMinutesAndQuantity(t *testing.T) {
	for _, tt := range []struct {
		input    string
		seconds  *int
		quantity *int
	}{
		{"", nil, nil},
		{"0", nil, nil},
		{"-5", nil, nil},
		{"abc", nil, nil},
		{"5", intPtr(300), intPtr(5)},
		{"120", intPtr(7200), intPtr(120)},
		{"1000", intPtr(60000), intPtr(1000)},
	} {
		checkParsed(t, "parseTimeSpentMinutes", tt.input, parseTimeSpentMinutes(tt.input), tt.seconds)
		checkParsed(t, "parseQuantity", tt.input, parseQuantity(tt.input), tt.quantity)
	}
}

func TestParseOptionalString(t *testing.T) {
	for _, tt := range []struct {
		input string
		want  *string
	}{
		{"", nil},
		{" \t \n", nil},
		{"These are my notes", strPtr("These are my notes")},
		{"  Some notes here  ", strPtr("Some notes here")},
		{"Notes with   multiple   spaces", strPtr("Notes with   multiple   spaces")},
		{"a", strPtr("a")},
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
