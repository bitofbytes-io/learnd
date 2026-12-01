package migrate

import (
	"context"
	"database/sql"
	"time"

	"github.com/pressly/goose/v3/lock"
)

// Keep these budgets aligned in Dined and Learnd and below the deployment's
// 90-second healthcheck start period: connect 10s + migrate 60s + cleanup 5s.
const (
	// startupTimeout bounds all migration work, including lock waiting.
	startupTimeout = 60 * time.Second
	// lockRetries is the number of one-second retries after the initial lock
	// acquisition attempt (about 30 seconds of waiting when queries respond
	// promptly).
	lockRetries uint64 = 30
	// unlockRetries is the number of one-second retries after the initial
	// unlock attempt (about 5 seconds of waiting when queries respond promptly).
	unlockRetries uint64 = 5
	// unlockTimeout bounds the detached unlock context, including an in-flight
	// query that the retry count cannot interrupt.
	unlockTimeout = 5 * time.Second
)

// boundedUnlockLocker adds a deadline to SessionUnlock. Goose detaches the
// unlock context from the startup deadline, so a stalled pg_advisory_unlock
// would otherwise block startup until the database responds.
type boundedUnlockLocker struct {
	lock.SessionLocker
}

func (l boundedUnlockLocker) SessionUnlock(ctx context.Context, conn *sql.Conn) error {
	ctx, cancel := context.WithTimeout(ctx, unlockTimeout)
	defer cancel()
	return l.SessionLocker.SessionUnlock(ctx, conn)
}
