package handler

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/drywaters/learnd/internal/model"
	"github.com/google/uuid"
)

func TestUpdate(t *testing.T) {
	id := uuid.New()
	entry := createTestEntry(id)
	tests := []struct {
		name string
		form url.Values
		want model.UpdateEntryInput
	}{
		{
			name: "all fields",
			form: url.Values{
				"tag":         {"go"},
				"time_spent":  {"30"},
				"quantity":    {"1"},
				"notes":       {"Test notes"},
				"title":       {"Updated Title"},
				"description": {"Updated Description"},
				"summary":     {"Updated Summary"},
				"source_type": {"youtube"},
			},
			want: model.UpdateEntryInput{
				Tag:              model.Some(strPtr("go")),
				TimeSpentSeconds: model.Some(intPtr(1800)),
				Quantity:         model.Some(intPtr(1)),
				Notes:            model.Some(strPtr("Test notes")),
				Title:            model.Some(strPtr("Updated Title")),
				Description:      model.Some(strPtr("Updated Description")),
				SummaryText:      model.Some(strPtr("Updated Summary")),
				SourceType:       sourceTypePtr(model.SourceTypeYouTube),
			},
		},
		{
			name: "empty fields clear optional values but leave source type unchanged",
			form: url.Values{"title": {""}, "description": {"   "}, "summary": {""}, "source_type": {""}},
			want: model.UpdateEntryInput{
				Title:       model.Some[*string](nil),
				Description: model.Some[*string](nil),
				SummaryText: model.Some[*string](nil),
			},
		},
		{
			name: "case-insensitive source type",
			form: url.Values{"source_type": {"PODCAST"}},
			want: model.UpdateEntryInput{SourceType: sourceTypePtr(model.SourceTypePodcast)},
		},
		{
			name: "invalid source type is ignored",
			form: url.Values{"title": {"Valid Title"}, "source_type": {"invalid_type"}},
			want: model.UpdateEntryInput{Title: model.Some(strPtr("Valid Title"))},
		},
		{
			name: "omitted fields are unchanged",
			form: url.Values{"notes": {"Only notes"}},
			want: model.UpdateEntryInput{Notes: model.Some(strPtr("Only notes"))},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &mockEntryRepo{entry: entry}
			req := entryFormRequest(http.MethodPut, "/api/entries/"+id.String(), tt.form)
			rec := serveEntry(t, setupTestHandler(mock, false), req, http.StatusOK)

			if mock.updateInput == nil {
				t.Fatal("Update was not called")
			}
			if mock.updateID != id || !reflect.DeepEqual(*mock.updateInput, tt.want) {
				got, _ := json.Marshal(mock.updateInput)
				want, _ := json.Marshal(tt.want)
				t.Errorf("Update(%s, %s), want Update(%s, %s)", mock.updateID, got, id, want)
			}
			checkEditToast(t, mock, rec, "Entry updated")
		})
	}
}

func TestUpdateRejectsInvalidTag(t *testing.T) {
	mock := &mockEntryRepo{}
	req := entryFormRequest(http.MethodPut, "/api/entries/"+uuid.NewString(), url.Values{"tag": {"has spaces"}})
	rec := serveEntry(t, setupTestHandler(mock, false), req, http.StatusUnprocessableEntity)
	if mock.updateInput != nil {
		t.Error("Update called with an invalid tag")
	}
	if !strings.Contains(rec.Body.String(), "invalid tag") {
		t.Errorf("body = %q, want invalid tag", rec.Body.String())
	}
}
