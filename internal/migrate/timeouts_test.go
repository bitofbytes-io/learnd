package migrate

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/drywaters/learnd/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3/lock"
)

func testApply(ctx context.Context, pool *pgxpool.Pool, fsys fstest.MapFS, lockPolls uint64) error {
	return applyWithLockRetries(ctx, pool, fsys, discard, lockPolls)
}

func holdMigrationLock(t *testing.T, pool *pgxpool.Pool) func() {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", lock.DefaultLockID); err != nil {
		conn.Release()
		t.Fatal(err)
	}
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, err := conn.Exec(ctx, "SELECT pg_advisory_unlock($1)", lock.DefaultLockID)
		conn.Release()
		if err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(release)
	return release
}

func TestApplyLockWaitIsBounded(t *testing.T) {
	for _, mode := range []string{"lock deadline", "total deadline", "caller cancellation"} {
		t.Run(mode, func(t *testing.T) {
			pool := testdb.NewEmpty(t)
			release := holdMigrationLock(t, pool)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			lockPolls := lockRetries
			var wantErr error
			var wantMsg string
			switch mode {
			case "lock deadline":
				// Goose gives up after the configured polls, without a context error.
				lockPolls = 1
				wantMsg = "failed to acquire lock"
			case "total deadline":
				wantErr = context.DeadlineExceeded
				ctx, cancel = context.WithTimeout(ctx, 150*time.Millisecond)
				defer cancel()
			case "caller cancellation":
				wantErr = context.Canceled
				timer := time.AfterFunc(150*time.Millisecond, cancel)
				defer timer.Stop()
			}
			fsys := fstest.MapFS{"001_probe.sql": {Data: []byte("-- +goose Up\nCREATE TABLE deadline_probe (id INT);\n")}}
			start := time.Now()
			err := testApply(ctx, pool, fsys, lockPolls)
			if err == nil || (wantErr != nil && !errors.Is(err, wantErr)) {
				t.Fatalf("apply error = %v, want %v", err, wantErr)
			}
			if wantMsg != "" && !strings.Contains(err.Error(), wantMsg) {
				t.Fatalf("apply error = %v, want lock acquisition failure %q", err, wantMsg)
			}
			if elapsed := time.Since(start); elapsed > 3*time.Second {
				t.Fatalf("lock wait exceeded test budget: %v", elapsed)
			}
			var versionTable *string
			if err := pool.QueryRow(context.Background(), "SELECT to_regclass('goose_db_version')::text").Scan(&versionTable); err != nil {
				t.Fatal(err)
			}
			// Goose may initialize its version table while checking for pending
			// work, but it must not record or execute a migration without the lock.
			if versionTable != nil && len(appliedVersions(t, pool)) != 0 {
				t.Fatal("lock waiter recorded a migration before acquiring the lock")
			}
			var probeTable *string
			if err := pool.QueryRow(context.Background(), "SELECT to_regclass('deadline_probe')::text").Scan(&probeTable); err != nil {
				t.Fatal(err)
			}
			if probeTable != nil {
				t.Fatal("lock waiter executed migration DDL")
			}
			release()
			if err := testApply(context.Background(), pool, fsys, lockRetries); err != nil {
				t.Fatalf("retry after releasing lock: %v", err)
			}
			if got := appliedVersions(t, pool); len(got) != 1 || got[0] != 1 {
				t.Fatalf("versions = %v, want [1]", got)
			}
		})
	}
}

func TestApplyInterruptedSQLRollsBackAndReleasesLock(t *testing.T) {
	const (
		// The deadline must outlast the observation window so slow CI can still
		// see the SQL running, yet stay well below the migration's pg_sleep(10).
		slowSQLObserveBudget = 3 * time.Second
		totalDeadline        = 5 * time.Second
		interruptGrace       = 3 * time.Second
	)
	for _, mode := range []string{"total deadline", "caller cancellation"} {
		t.Run(mode, func(t *testing.T) {
			pool := testdb.NewEmpty(t)
			first := fstest.MapFS{"001_probe.sql": {Data: []byte("-- +goose Up\nCREATE TABLE deadline_probe (id INT);\n")}}
			if err := testApply(context.Background(), pool, first, lockRetries); err != nil {
				t.Fatal(err)
			}
			pending := fstest.MapFS{
				"001_probe.sql": first["001_probe.sql"],
				"002_slow.sql":  {Data: []byte("-- +goose Up\nALTER TABLE deadline_probe ADD COLUMN note TEXT;\nSELECT pg_sleep(10) /* migration_cancel_probe */;\n")},
			}
			ctx, cancel := context.WithTimeout(context.Background(), totalDeadline)
			defer cancel()
			wantErr := context.DeadlineExceeded
			// Once observed, the deadline subtest still has to wait out its deadline.
			completionBudget := totalDeadline + interruptGrace
			if mode == "caller cancellation" {
				ctx, cancel = context.WithCancel(context.Background())
				defer cancel()
				wantErr = context.Canceled
				completionBudget = interruptGrace
			}
			done := make(chan error, 1)
			start := time.Now()
			go func() { done <- testApply(ctx, pool, pending, lockRetries) }()
			// Observe the SQL in PostgreSQL so cancellation definitely interrupts the
			// migration itself, after its ALTER TABLE and lock acquisition.
			waitCtx, stopWait := context.WithTimeout(context.Background(), slowSQLObserveBudget)
			defer stopWait()
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				var active bool
				if err := pool.QueryRow(waitCtx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid() AND state = 'active' AND query LIKE '%pg_sleep(10)%migration_cancel_probe%')`).Scan(&active); err != nil {
					t.Fatal(err)
				}
				if active {
					break
				}
				select {
				case err := <-done:
					t.Fatalf("migration ended before slow SQL was observed: %v", err)
				case <-waitCtx.Done():
					t.Fatal("slow SQL never became active")
				case <-ticker.C:
				}
			}
			if mode == "caller cancellation" {
				cancel()
			}
			select {
			case err := <-done:
				if !errors.Is(err, wantErr) {
					t.Fatalf("apply error = %v, want %v", err, wantErr)
				}
			case <-time.After(completionBudget):
				t.Fatal("interrupted migration did not stop")
			}
			if elapsed := time.Since(start); elapsed > slowSQLObserveBudget+completionBudget {
				t.Fatalf("migration exceeded test budget: %v", elapsed)
			}
			if got := appliedVersions(t, pool); len(got) != 1 || got[0] != 1 {
				t.Fatalf("versions = %v, want [1]", got)
			}
			var columns int
			if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'deadline_probe' AND column_name = 'note'").Scan(&columns); err != nil {
				t.Fatal(err)
			}
			if columns != 0 {
				t.Fatal("canceled migration left partial DDL")
			}
			pending["002_slow.sql"].Data = []byte("-- +goose Up\nALTER TABLE deadline_probe ADD COLUMN note TEXT;\n")
			// A distinct pool proves the failed migration did not retain a session lock.
			retryPool, err := pgxpool.NewWithConfig(context.Background(), pool.Config())
			if err != nil {
				t.Fatal(err)
			}
			defer retryPool.Close()
			retryCtx, stopRetry := context.WithTimeout(context.Background(), 3*time.Second)
			defer stopRetry()
			if err := testApply(retryCtx, retryPool, pending, lockRetries); err != nil {
				t.Fatalf("retry after interruption: %v", err)
			}
			if got := appliedVersions(t, pool); len(got) != 2 || got[1] != 2 {
				t.Fatalf("retry versions = %v, want [1 2]", got)
			}
		})
	}
}

func TestApplyWaitsForAdvisoryLock(t *testing.T) {
	pool := testdb.NewEmpty(t)
	release := holdMigrationLock(t, pool)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Apply(ctx, pool, discard) }()
	select {
	case err := <-done:
		t.Fatalf("Apply finished while the lock was held: %v", err)
	case <-time.After(1500 * time.Millisecond):
	}
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("apply after unlock: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("Apply did not finish after lock release")
	}
	if got := appliedVersions(t, pool); len(got) != embeddedCount(t) {
		t.Fatalf("versions = %v, want all embedded versions", got)
	}
}

type recordingLocker struct {
	unlockDeadline time.Time
	hasDeadline    bool
}

func (*recordingLocker) SessionLock(context.Context, *sql.Conn) error { return nil }

func (l *recordingLocker) SessionUnlock(ctx context.Context, _ *sql.Conn) error {
	l.unlockDeadline, l.hasDeadline = ctx.Deadline()
	return nil
}

func TestBoundedUnlockLockerAddsDeadlineToDetachedContext(t *testing.T) {
	inner := &recordingLocker{}
	// Goose passes a context detached from the startup deadline.
	detached := context.WithoutCancel(context.Background())
	before := time.Now()
	if err := (boundedUnlockLocker{inner}).SessionUnlock(detached, nil); err != nil {
		t.Fatal(err)
	}
	after := time.Now()
	if !inner.hasDeadline {
		t.Fatal("unlock context has no deadline")
	}
	// The deadline is set inside the call, so it must fall within unlockTimeout of
	// timestamps taken before and after it.
	if earliest, latest := before.Add(unlockTimeout), after.Add(unlockTimeout); inner.unlockDeadline.Before(earliest) || inner.unlockDeadline.After(latest) {
		t.Fatalf("unlock deadline = %v, want between %v and %v", inner.unlockDeadline, earliest, latest)
	}
}
