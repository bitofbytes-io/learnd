package model

import "time"

const MinBackfillInterval = 20 * time.Second

// YouTubeBackfill describes the providers available on this replica.
type YouTubeBackfill struct {
	YouTube, Gemini bool
	Interval        time.Duration
}

func (b YouTubeBackfill) Delay() time.Duration {
	return max(MinBackfillInterval, b.Interval)
}

type YouTubeBackfillStatus struct {
	Revision                 string
	Total, Remaining         int
	Fetches, Summaries       int
	Paused, Limited, Waiting bool
}
