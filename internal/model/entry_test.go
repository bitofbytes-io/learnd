package model

import "testing"

// These strings are stored in PostgreSQL. Renaming one requires a data migration.
func TestPersistedValues(t *testing.T) {
	sources := [...]SourceType{SourceTypeYouTube, SourceTypePodcast, SourceTypeArticle, SourceTypeDoc, SourceTypeOther}
	if want := [...]SourceType{"youtube", "podcast", "article", "doc", "other"}; sources != want {
		t.Errorf("source types = %q, want %q", sources, want)
	}

	statuses := [...]ProcessingStatus{StatusPending, StatusProcessing, StatusOK, StatusFailed, StatusSkipped}
	if want := [...]ProcessingStatus{"pending", "processing", "ok", "failed", "skipped"}; statuses != want {
		t.Errorf("processing statuses = %q, want %q", statuses, want)
	}
}

func TestSomeNilClearsOnlyTheSuppliedField(t *testing.T) {
	update := UpdateEntryInput{Title: Some[*string](nil)}
	if !update.Title.Set || update.Title.Value != nil || update.Notes.Set {
		t.Errorf("want title cleared and notes unchanged, got %+v", update)
	}
}
