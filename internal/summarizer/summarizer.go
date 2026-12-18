package summarizer

import (
	"context"

	"github.com/drywaters/learnd/internal/model"
)

// Input contains the data to be summarized
type Input struct {
	Title       string
	Description string
	SourceType  model.SourceType
	Tag         string
}

// Summarizer defines the interface for AI-powered text summarization
type Summarizer interface {
	// Summarize generates a concise summary from the provided input
	// Returns a 1-2 sentence summary suitable for learning logs
	Summarize(ctx context.Context, input Input) (*model.Summary, error)
}
