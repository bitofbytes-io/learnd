package enricher

import (
	"context"
	"time"

	"github.com/drywaters/learnd/internal/model"
)

// Result contains extracted metadata from a URL
type Result struct {
	CanonicalURL   string
	Domain         string
	SourceType     model.SourceType
	Title          string
	Description    string
	PublishedAt    *time.Time
	RuntimeSeconds *int
	Metadata       map[string]interface{}
}

// Enricher extracts metadata from URLs
type Enricher interface {
	// CanHandle returns true if this enricher can process the URL
	CanHandle(url string) bool

	// Enrich extracts metadata from the URL
	Enrich(ctx context.Context, url string) (*Result, error)
}

// Registry manages enrichers and routes URLs to appropriate handlers
type Registry struct {
	providers []Enricher
	fallback  Enricher
}

// NewRegistry tries providers in order and uses fallback only if none match.
func NewRegistry(fallback Enricher, providers ...Enricher) *Registry {
	if fallback == nil {
		panic("fallback enricher must not be nil")
	}
	return &Registry{providers: providers, fallback: fallback}
}

// Enrich returns the first matching provider's result, including any error.
func (r *Registry) Enrich(ctx context.Context, url string) (*Result, error) {
	for _, e := range r.providers {
		if e.CanHandle(url) {
			return e.Enrich(ctx, url)
		}
	}
	return r.fallback.Enrich(ctx, url)
}
