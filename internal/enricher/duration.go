package enricher

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Video and podcast feeds use ISO days/hours/minutes/seconds, clock
// durations or integer seconds. Discard fractional seconds consistently.
var (
	isoDuration   = regexp.MustCompile(`^P(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)(?:\.\d+)?S)?)?$`)
	clockDuration = regexp.MustCompile(`^(?:(\d+):)?(\d+):([0-5]?\d)(?:\.\d+)?$`)
)

func parseDuration(raw string) int {
	raw = strings.TrimSpace(raw)
	switch {
	case strings.HasPrefix(raw, "P"):
		parts := isoDuration.FindStringSubmatch(raw)
		if parts == nil || strings.HasSuffix(raw, "T") {
			return 0
		}
		return durationSeconds(parts[1:], []int{86400, 3600, 60, 1})
	case strings.Contains(raw, ":"):
		parts := clockDuration.FindStringSubmatch(raw)
		if parts == nil {
			return 0
		}
		if parts[1] != "" {
			minutes, err := strconv.Atoi(parts[2])
			if err != nil || minutes >= 60 {
				return 0
			}
		}
		return durationSeconds(parts[1:], []int{3600, 60, 1})
	default:
		return positiveSeconds(raw)
	}
}

func positiveSeconds(raw string) int {
	n, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 31)
	if err != nil {
		return 0
	}
	return int(n)
}

// Reject values that cannot fit in the database before doing arithmetic.
func durationSeconds(parts []string, units []int) int {
	total := 0
	for i, part := range parts {
		if part == "" {
			continue
		}
		n, err := strconv.Atoi(part)
		if err != nil || n > (math.MaxInt32-total)/units[i] {
			return 0
		}
		total += n * units[i]
	}
	return total
}
