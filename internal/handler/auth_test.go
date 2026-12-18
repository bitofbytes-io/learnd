package handler

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestLoginRedirectValidation(t *testing.T) {
	valid := []string{"/", "/entries/123", "/entries?tag=go#summary", "/search?q=https%3A%2F%2Fexample.test", "/my%20entry"}
	invalid := []string{"", "https://example.test", "//example.test", "//", "///example.test", "%2F%2Fevil.test", `/\example.test`, `/%5cexample.test`, "/%2fexample.test", "/%0d%0aLocation:evil", "/\t/evil", "relative", "javascript:alert(1)"}
	for _, path := range valid {
		if localRedirect(path) == nil {
			t.Errorf("rejected %q", path)
		}
	}
	for _, path := range invalid {
		if localRedirect(path) != nil {
			t.Errorf("accepted %q", path)
		}
		form := url.Values{"api_key": {"secret"}, "redirect": {path}}
		req := entryFormRequest(http.MethodPost, "/login", form)
		recorder := httptest.NewRecorder()
		NewAuthHandler("secret", false).Login(recorder, req)
		if got := recorder.Header().Get("Location"); got != "/" {
			t.Errorf("unsafe redirect %q became %q", path, got)
		}
	}
}

func TestSessionCookieLifecycle(t *testing.T) {
	h := NewAuthHandler("secret", true)
	for _, tt := range []struct {
		path    string
		handler http.HandlerFunc
		value   string
		age     int
	}{
		{"/login", h.Login, "secret", 90 * 24 * 60 * 60}, {"/logout", h.Logout, "", -1},
	} {
		rec := httptest.NewRecorder()
		tt.handler(rec, entryFormRequest(http.MethodPost, tt.path, url.Values{"api_key": {"secret"}}))
		cookies := rec.Result().Cookies()
		if len(cookies) != 1 {
			t.Fatalf("%s returned %d cookies", tt.path, len(cookies))
		}
		c := cookies[0]
		if c.Name != "learnd_session" || c.Value != tt.value || c.Path != "/" || c.MaxAge != tt.age || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode {
			t.Errorf("%s session cookie attributes changed", tt.path)
		}
	}
}
