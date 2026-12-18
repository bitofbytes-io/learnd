// Package testdb provides isolated schemas for PostgreSQL regression tests.
package testdb

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/migrations"
)

// New returns a pool whose search_path is a fresh schema built by applying the
// embedded migrations with goose, as production does. It cannot use
// internal/migrate because that package's tests import testdb.
func New(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := NewEmpty(t)
	db := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() { _ = db.Close() })
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.Files,
		goose.WithDisableGlobalRegistry(true),
	)
	if err != nil {
		t.Fatalf("migrations: %v", err)
	}
	if _, err := provider.Up(context.Background()); err != nil {
		t.Fatalf("migrations: %v", err)
	}
	return pool
}

// NewEmpty returns a pool whose search_path is a fresh schema with no tables.
func NewEmpty(t *testing.T) *pgxpool.Pool {
	t.Helper()
	databaseURL := os.Getenv("LEARND_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set LEARND_TEST_DATABASE_URL to run PostgreSQL regressions")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	schema := "test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); admin.Close() })
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	config.MaxConns = 6
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// SeedSummaryCache inserts one cached response, failing on an unexpected prior write.
func SeedSummaryCache(t *testing.T, pool *pgxpool.Pool, hash, url, text string) {
	t.Helper()
	_, err := pool.Exec(t.Context(), `INSERT INTO summary_cache (url_hash, canonical_url, summary_text, provider, model, version)
 VALUES ($1, $2, $3, 'fake', 'cached-model', '1')`, hash, url, text)
	if err != nil {
		t.Fatal(err)
	}
}

// RequireEntry fails the test at the lookup instead of dereferencing a missing row.
func RequireEntry(t *testing.T, repo interface {
	GetByID(context.Context, uuid.UUID) (*model.Entry, error)
}, id uuid.UUID) *model.Entry {
	t.Helper()
	entry, err := repo.GetByID(t.Context(), id)
	if err != nil || entry == nil {
		t.Fatalf("load entry %s: %v", id, err)
	}
	return entry
}
