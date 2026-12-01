package migrate

import "time"

// Keep these budgets aligned in Dined and Learnd and below the deployment's
// 90-second healthcheck start period: connect 10s + migrate 60s + cleanup 5s.
const (
	// startupTimeout bounds all migration work, including lock waiting.
	startupTimeout = 60 * time.Second
	// lockRetries is the number of one-second lock polls (about 30 seconds).
	lockRetries uint64 = 30
	// unlockRetries is the number of one-second unlock attempts (about 5 seconds).
	unlockRetries uint64 = 5
)
