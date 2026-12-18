package handler

import (
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/drywaters/learnd/internal/activitytime"
	"github.com/drywaters/learnd/internal/model"
)

// parseEntryFields uses the same validation on capture and edit. An omitted
// field leaves the stored value alone. A blank field explicitly clears it.
func parseEntryFields(form url.Values, loc *time.Location) (*model.UpdateEntryInput, error) {
	input := &model.UpdateEntryInput{
		Notes:       optionalText(form, "notes"),
		Title:       optionalText(form, "title"),
		Description: optionalText(form, "description"),
		SummaryText: optionalText(form, "summary"),
		SourceType:  parseSourceType(form.Get("source_type")),
	}
	if form.Has("tag") {
		tag, err := parseTag(form.Get("tag"))
		if err != nil {
			return nil, err
		}
		input.Tag = model.Some(tag)
	}
	if form.Has("occurred_at") || form.Get("occurred_at_offset") != "" {
		when, err := activitytime.Parse(form.Get("occurred_at"), form.Get("occurred_at_offset"), loc)
		if err != nil {
			return nil, err
		}
		input.OccurredAt = model.Some(when)
	}
	var err error
	input.TimeSpentSeconds, err = optionalNumber(form, "time_spent", 60)
	if err != nil {
		return nil, err
	}
	input.Quantity, err = optionalNumber(form, "quantity", 1)
	if err != nil {
		return nil, err
	}
	return input, nil
}

func optionalText(form url.Values, name string) model.Optional[*string] {
	return model.Optional[*string]{Set: form.Has(name), Value: parseOptionalString(form.Get(name))}
}

// The database stores both quantities and seconds as signed integers.
func optionalNumber(form url.Values, name string, scale int) (model.Optional[*int], error) {
	field := model.Optional[*int]{Set: form.Has(name)}
	raw := strings.TrimSpace(form.Get(name))
	if raw == "" {
		return field, nil
	}
	value, err := strconv.Atoi(raw)
	maximum := math.MaxInt32 / scale
	if err != nil || value < 1 || value > maximum {
		return field, fmt.Errorf("%s must be a whole number between 1 and %d", strings.ReplaceAll(name, "_", " "), maximum)
	}
	field.Value = new(value * scale)
	return field, nil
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
