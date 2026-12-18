package repository

import (
	"context"
	"fmt"

	"github.com/drywaters/learnd/internal/model"
	"github.com/jackc/pgx/v5"
)

func (c *JobClaim) summaryURL() string {
	if u := c.Entry.CanonicalURL; u != nil && *u != "" {
		return *u
	}
	return c.Entry.SourceURL
}

// CachedSummary returns the cached result for the URL captured at claim time.
func (r *EntryRepository) CachedSummary(ctx context.Context, claim *JobClaim) (*model.Summary, error) {
	query := `
		SELECT summary_text, provider, model, version, created_at
		FROM summary_cache
		WHERE url_hash = $1
	`

	var result model.Summary
	err := r.pool.QueryRow(ctx, query, SummaryURLHash(claim.summaryURL())).Scan(
		&result.Text, &result.Provider, &result.Model, &result.Version, &result.GeneratedAt)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get summary cache: %w", err)
	}

	return &result, nil
}
