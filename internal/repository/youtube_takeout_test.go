package repository

import (
	"strings"
	"testing"
	"time"

	"github.com/drywaters/learnd/internal/model"
	"github.com/drywaters/learnd/internal/takeout"
	"github.com/drywaters/learnd/internal/testdb"
)

func TestTakeoutDedupUsesStoredPrecision(t *testing.T) {
	repo := NewEntryRepository(testdb.New(t))
	const source = "https://youtu.be/TestVideo_1"
	const row = `<div class="outer-cell"><div class="content-cell">Watched <a href="` + source + `">Synthetic</a><br>Dec 16, 2026, 10:04:01.`
	const end = ` AM EST</div></div>`
	history, err := takeout.ParseYouTubeHistory(strings.NewReader(
		row + "123456100" + end + row + "123456900" + end +
			row + "123457100" + end + row + "123457900" + end))
	if err != nil || len(history.Events) != 4 {
		t.Fatalf("expected four fractional watch records: %+v, %v", history, err)
	}
	if history.Events[0].OccurredAt.Nanosecond() != 123456100 {
		t.Fatal("parser unexpectedly discarded the source precision")
	}
	// A manually captured short URL, with a watch time equal at storage precision.
	manualTime := time.Date(2026, 12, 16, 15, 4, 1, 123456000, time.UTC)
	if _, err := repo.Create(t.Context(), &model.CreateEntryInput{
		SourceURL: source, NormalizedURL: source, OccurredAt: &manualTime,
	}); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		apply bool
		want  TakeoutResult
	}{
		{false, TakeoutResult{New: 1, Duplicates: 3}},
		{true, TakeoutResult{New: 1, Duplicates: 3}},
		{false, TakeoutResult{New: 0, Duplicates: 4}},
		{true, TakeoutResult{New: 0, Duplicates: 4}},
	} {
		if got, err := repo.ImportYouTubeHistory(t.Context(), history.Events, tt.apply); err != nil || got != tt.want {
			t.Fatalf("apply %v: got %+v, %v, want %+v", tt.apply, got, err, tt.want)
		}
	}
}
