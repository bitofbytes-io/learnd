package handler

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/drywaters/learnd/internal/model"
)

// formOptional parses a form field only when the request sent it.
func formOptional[T any](r *http.Request, name string, parse func(string) T) model.Optional[T] {
	values, ok := r.Form[name]
	if !ok || len(values) == 0 {
		return model.Optional[T]{}
	}
	return model.Some(parse(values[0]))
}

var tagRegex = regexp.MustCompile(`^[a-z0-9-]+$`)

// parseTag trims whitespace, lowercases the input, and validates it as a single tag.
// Returns nil if empty, or an error if the tag contains invalid characters.
func parseTag(tagStr string) (*string, error) {
	tag := strings.ToLower(strings.TrimSpace(tagStr))
	if tag == "" {
		return nil, nil
	}
	if !tagRegex.MatchString(tag) {
		return nil, fmt.Errorf("invalid tag: only lowercase letters, numbers, and hyphens are allowed")
	}
	return &tag, nil
}

// parseTimeSpentMinutes converts positive minutes to seconds.
func parseTimeSpentMinutes(s string) *int {
	return parsePositiveInt(s, 60)
}

func parseQuantity(s string) *int {
	return parsePositiveInt(s, 1)
}

func parsePositiveInt(s string, multiplier int) *int {
	v, err := strconv.Atoi(s)
	if err != nil || v <= 0 {
		return nil
	}
	return new(v * multiplier)
}

// parseOptionalString trims a string and returns a pointer if non-empty.
// Returns nil if the trimmed result is empty.
func parseOptionalString(s string) *string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func parseSourceType(s string) *model.SourceType {
	st := model.SourceType(strings.TrimSpace(strings.ToLower(s)))
	switch st {
	case model.SourceTypeYouTube, model.SourceTypePodcast, model.SourceTypeArticle, model.SourceTypeDoc, model.SourceTypeOther:
		return &st
	default:
		return nil
	}
}
