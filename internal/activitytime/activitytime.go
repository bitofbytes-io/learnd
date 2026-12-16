// Package activitytime converts explicit activity times and app-local form inputs.
package activitytime

import (
	"errors"
	"strings"
	"time"
)

const localDateTime = "2006-01-02T15:04:05"

// Parse accepts an RFC3339 instant or a browser datetime-local value in loc.
// For repeated wall times, an explicit UTC offset must match one of the zone's
// offsets at that wall time. A skipped wall time is never silently normalized.
func Parse(raw, offset string, loc *time.Location) (*time.Time, error) {
	raw, offset = strings.TrimSpace(raw), strings.TrimSpace(offset)
	if raw == "" {
		if offset != "" {
			return nil, errors.New("enter a watched/listened date and time before adding an offset")
		}
		return nil, nil
	}
	if offset == "" && (len(raw) == len("2006-01-02T15:04:05Z") || len(raw) == len("2006-01-02T15:04:05+00:00")) {
		if t, err := time.Parse(time.RFC3339Nano, raw); err == nil && t.Year() >= 1 {
			// Go's RFC3339 decoder permits +24:00 and +00:60; don't.
			if strings.HasSuffix(raw, "Z") || validOffset(raw[len(raw)-6:]) {
				return new(t.UTC()), nil
			}
			return nil, errors.New("invalid UTC offset")
		}
	}
	if len(raw) == len("2006-01-02T15:04") {
		raw += ":00"
	}
	wall, err := time.Parse(localDateTime, raw)
	if err != nil || wall.Year() < 1 || wall.Format(localDateTime) != raw {
		return nil, errors.New("invalid watched/listened date and time")
	}
	if offset != "" && !validOffset(offset) {
		return nil, errors.New("enter the UTC offset as +HH:MM or -HH:MM (for example, -05:00)")
	}
	matches := possibleInstants(wall, loc)
	if len(matches) == 0 {
		return nil, errors.New("that local time does not exist in " + loc.String() + "; choose another time")
	}
	if offset != "" {
		for _, match := range matches {
			if match.In(loc).Format("-07:00") == offset {
				return new(match), nil
			}
		}
		return nil, errors.New("that UTC offset does not match the local time in " + loc.String())
	}
	if len(matches) > 1 {
		return nil, errors.New("that local time occurs twice; enter its UTC offset (" +
			matches[0].In(loc).Format("-07:00") + " or " + matches[1].In(loc).Format("-07:00") + ")")
	}
	return new(matches[0]), nil
}

func validOffset(s string) bool {
	if len(s) != 6 || (s[0] != '+' && s[0] != '-') || s[3] != ':' {
		return false
	}
	for _, i := range []int{1, 2, 4, 5} {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s[1:3] <= "23" && s[4:6] <= "59"
}

// possibleInstants visits offsets in effect around this wall time. The zone
// bounds capture non-hour changes (e.g. Lord Howe Island's 30-minute shift).
func possibleInstants(wall time.Time, loc *time.Location) []time.Time {
	var matches []time.Time
	for probe, limit := wall.Add(-24*time.Hour), wall.Add(24*time.Hour); !probe.After(limit); {
		local := probe.In(loc)
		_, offset := local.Zone()
		match := wall.Add(-time.Duration(offset) * time.Second)
		if match.In(loc).Format(localDateTime) == wall.Format(localDateTime) &&
			(len(matches) == 0 || !matches[len(matches)-1].Equal(match)) {
			matches = append(matches, match)
		}
		_, end := local.ZoneBounds()
		if !end.After(probe) {
			break
		}
		probe = end
	}
	return matches
}

// FormatInput returns an app-local form value and the offset only when needed
// to preserve which occurrence of a repeated wall time was selected.
func FormatInput(value *time.Time, loc *time.Location) (string, string) {
	if value == nil {
		return "", ""
	}
	local := value.In(loc)
	input := local.Format(localDateTime)
	wall, _ := time.Parse(localDateTime, input)
	if len(possibleInstants(wall, loc)) > 1 {
		return input, local.Format("-07:00")
	}
	return input, ""
}
