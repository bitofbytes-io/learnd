package model

import (
	"strings"
	"time"

	"github.com/google/uuid"
)

// SourceType represents the type of content source
type SourceType string

const (
	SourceTypeYouTube SourceType = "youtube"
	SourceTypePodcast SourceType = "podcast"
	SourceTypeArticle SourceType = "article"
	SourceTypeDoc     SourceType = "doc"
	SourceTypeOther   SourceType = "other"
)

// ProcessingStatus represents the status of async processing
type ProcessingStatus string

const (
	// Dedicated statuses keep older workers from claiming paced jobs.
	StatusBackfillPending    ProcessingStatus = "backfill_pending"
	StatusBackfillProcessing ProcessingStatus = "backfill_processing"
	StatusPending            ProcessingStatus = "pending"
	StatusProcessing         ProcessingStatus = "processing"
	StatusOK                 ProcessingStatus = "ok"
	StatusFailed             ProcessingStatus = "failed"
	StatusSkipped            ProcessingStatus = "skipped"
)

// Entry represents a learning log entry
type Entry struct {
	ID               uuid.UUID
	CreatedAt        time.Time
	UpdatedAt        time.Time
	OccurredAt       *time.Time // optional watched/listened instant; never changes CreatedAt
	YouTubeTakeoutAt *time.Time // original instant, retained for idempotent imports

	// User input
	SourceURL        string
	NormalizedURL    string
	Tag              *string
	TimeSpentSeconds *int
	Quantity         *int
	Notes            *string

	// Enriched fields
	CanonicalURL   *string
	Domain         *string
	SourceType     SourceType
	Title          *string
	Description    *string
	PublishedAt    *time.Time
	RuntimeSeconds *int
	MetadataJSON   []byte

	// Enrichment status
	EnrichmentStatus ProcessingStatus
	EnrichmentError  *string
	EnrichedAt       *time.Time

	// Summary fields
	SummaryText        *string
	SummaryStatus      ProcessingStatus
	SummaryError       *string
	SummaryProvider    *string
	SummaryModel       *string
	SummaryVersion     *string
	SummaryGeneratedAt *time.Time
}

// ActivityTime is the watched/listened instant, falling back to when this entry was saved.
func (e Entry) ActivityTime() time.Time {
	if e.OccurredAt != nil {
		return *e.OccurredAt
	}
	return e.CreatedAt
}

// CreateEntryInput represents input for creating a new entry
type CreateEntryInput struct {
	OccurredAt       *time.Time
	SourceURL        string
	NormalizedURL    string
	Tag              *string
	TimeSpentSeconds *int
	Quantity         *int
	Notes            *string
}

// Optional is an update value that is written only when Set is true, so a
// request can leave a field unchanged or clear it with a nil Value.
type Optional[T any] struct {
	Value T
	Set   bool
}

// Some returns an Optional that writes v.
func Some[T any](v T) Optional[T] {
	return Optional[T]{Value: v, Set: true}
}

// UpdateEntryInput represents input for updating an entry. Fields that are
// not Set keep their stored values.
type UpdateEntryInput struct {
	OccurredAt       Optional[*time.Time]
	Tag              Optional[*string]
	TimeSpentSeconds Optional[*int]
	Quantity         Optional[*int]
	Notes            Optional[*string]
	// Editable enriched fields
	Title       Optional[*string]
	Description Optional[*string]
	SummaryText Optional[*string]
	// SourceType cannot be cleared; nil leaves it unchanged.
	SourceType *SourceType
}

// HasSummaryContent checks the fields sent to the summary provider.
func (e *Entry) HasSummaryContent() bool {
	return (e.Title != nil && strings.TrimSpace(*e.Title) != "") ||
		(e.Description != nil && strings.TrimSpace(*e.Description) != "")
}

// Summary holds generated text and its provider metadata.
type Summary struct {
	Text        string
	Provider    string
	Model       string
	Version     string
	GeneratedAt time.Time
}
