package handler

import (
	"encoding/json"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

func captureRedirectAfterCreate(r *http.Request) string {
	if dashboardReturnTo(r) != "" {
		return "/"
	}
	return ""
}

func entryEditURL(id, returnTo string) string {
	path := fmt.Sprintf("/entries/%s/edit", id)
	if returnTo == "" || returnTo == "/" {
		return path
	}
	return path + "?return_to=" + url.QueryEscape(returnTo)
}

func sanitizeReturnTo(raw string) string {
	if localRedirect(raw) != nil {
		return raw
	}
	return "/"
}

func dashboardReturnTo(r *http.Request) string {
	current := htmxCurrentPath(r)
	if current == "/" || strings.HasPrefix(current, "/?") {
		return current
	}
	return ""
}

func htmxCurrentPath(r *http.Request) string {
	raw := strings.TrimSpace(r.Header.Get("HX-Current-URL"))
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	path := parsed.RequestURI()
	if localRedirect(path) == nil {
		return ""
	}
	return path
}

func formError(w http.ResponseWriter, msg string) {
	htmxError(w, "#form-error", msg)
}

func htmxError(w http.ResponseWriter, target, msg string) {
	w.Header().Set("HX-Retarget", target)
	w.Header().Set("HX-Reswap", "innerHTML")
	w.WriteHeader(http.StatusUnprocessableEntity)
	if _, err := fmt.Fprintf(w, `<p class="text-sm" style="color: var(--color-error);">%s</p>`, html.EscapeString(msg)); err != nil {
		slog.Warn("response write stopped", "error", err)
	}
}

func (h *EntryHandler) htmxToast(w http.ResponseWriter, msg string, entryID *uuid.UUID) {
	showToast := map[string]string{
		"message": msg,
	}
	if entryID != nil {
		showToast["id"] = entryID.String()
	}
	payload := map[string]map[string]string{
		"showToast": showToast,
	}
	if data, err := json.Marshal(payload); err == nil {
		w.Header().Set("HX-Trigger", string(data))
	}
}
