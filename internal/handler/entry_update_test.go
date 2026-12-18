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
				Tag:              model.Some(new("go")),
				TimeSpentSeconds: model.Some(new(1800)),
				Quantity:         model.Some(new(1)),
				Notes:            model.Some(new("Test notes")),
				Title:            model.Some(new("Updated Title")),
				Description:      model.Some(new("Updated Description")),
				SummaryText:      model.Some(new("Updated Summary")),
				SourceType:       new(model.SourceTypeYouTube),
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
			want: model.UpdateEntryInput{SourceType: new(model.SourceTypePodcast)},
		},
		{
			name: "invalid source type is ignored",
			form: url.Values{"title": {"Valid Title"}, "source_type": {"invalid_type"}},
			want: model.UpdateEntryInput{Title: model.Some(new("Valid Title"))},
		},
		{
			name: "omitted fields are unchanged",
			form: url.Values{"notes": {"Only notes"}},
			want: model.UpdateEntryInput{Notes: model.Some(new("Only notes"))},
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

func TestRejectInvalidEntryFields(t *testing.T) {
	for _, tt := range []struct{ name, value, message string }{
		{"tag", "has spaces", "invalid tag"}, {"quantity", "oops", "quantity"}, {"time_spent", "35791395", "time spent"},
	} {
		mock := &mockEntryRepo{}
		router := setupTestHandler(mock, false)
		form := url.Values{"url": {"https://example.test"}, tt.name: {tt.value}}
		for _, req := range []*http.Request{
			entryFormRequest(http.MethodPut, "/api/entries/"+uuid.NewString(), form),
			entryFormRequest(http.MethodPost, "/api/entries", form),
		} {
			rec := serveEntry(t, router, req, http.StatusUnprocessableEntity)
			if mock.createInput != nil || mock.updateInput != nil || !strings.Contains(rec.Body.String(), tt.message) {
				t.Errorf("%s invalid %s: %s", req.Method, tt.name, rec.Body.String())
			}
		}
	}
}
