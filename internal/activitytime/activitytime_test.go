package activitytime

import (
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ raw, offset, want, errorText string }{
		{"", "", "", ""},
		{"2026-12-16T10:04", "", "2026-12-16T15:04:00Z", ""},
		{"2026-12-16T10:04:01", "", "2026-12-16T15:04:01Z", ""},
		{"2026-12-16T10:04:01-08:00", "", "2026-12-16T18:04:01Z", ""},
		{"2026-12-16T10:04:01.123456Z", "", "2026-12-16T10:04:01.123456Z", ""},
		{"2026-12-16T10:04:01.123-08:00", "", "2026-12-16T18:04:01.123Z", ""},
		{"2026-12-16T10:04:01.123+24:00", "", "", "invalid UTC offset"},
		{"2026-03-08T02:30", "", "", "does not exist"},
		{"2026-11-01T01:30", "", "", "occurs twice"},
		{"2026-11-01T01:30", "-04:00", "2026-11-01T05:30:00Z", ""},
		{"2026-11-01T01:30", "-05:00", "2026-11-01T06:30:00Z", ""},
		{"2026-11-01T01:30", "-06:00", "", "does not match"},
		{"2026-11-01T01:30:00+00:60", "", "", "invalid UTC offset"},
		{"2026-02-30T01:30:00", "", "", "invalid"},
	} {
		t.Run(tt.raw+tt.offset, func(t *testing.T) {
			when, err := Parse(tt.raw, tt.offset, loc)
			if tt.errorText != "" {
				if err == nil || !strings.Contains(err.Error(), tt.errorText) {
					t.Fatalf("got %v, want error containing %q", err, tt.errorText)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			if when != nil {
				got = when.Format(time.RFC3339Nano)
			}
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
			if when != nil {
				input, repeated := FormatInput(when, loc)
				if len(input) != len("2006-01-02T15:04") {
					t.Fatalf("expected minute precision, got %q", input)
				}
				offset := ""
				if repeated != nil {
					offset = when.In(loc).Format("-07:00")
				}
				reparsed, err := Parse(input, offset, loc)
				if err != nil || !reparsed.Equal(when.Truncate(time.Minute)) {
					t.Fatalf("edit changed the displayed minute: %v, %v, %v", when, reparsed, err)
				}
			}
		})
	}
}
