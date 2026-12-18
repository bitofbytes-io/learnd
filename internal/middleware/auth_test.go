package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAuth(t *testing.T) {
	const origin = "http://learnd.example"
	for _, tt := range []struct {
		name, bearer, cookie, origin string
		status                       int
	}{
		{"bearer without origin", "Bearer secret", "", "", http.StatusNoContent},
		{"bad bearer takes precedence", "Bearer wrong", "secret", origin, http.StatusUnauthorized},
		{"missing origin", "", "secret", "", http.StatusForbidden},
		{"same origin", "", "secret", origin, http.StatusNoContent},
		{"stale cookie", "", "old", origin, http.StatusSeeOther},
		{"no credentials", "", "", origin, http.StatusSeeOther},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, origin+"/api/entries", nil)
			req.Header.Set("Authorization", tt.bearer)
			req.Header.Set("Origin", tt.origin)
			if tt.cookie != "" {
				req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: tt.cookie})
			} // #nosec G124 -- request fixture.
			rec := httptest.NewRecorder()
			called := false
			Auth("secret", true)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				called = true
				w.WriteHeader(http.StatusNoContent)
			})).ServeHTTP(rec, req)
			if rec.Code != tt.status || called != (tt.status == http.StatusNoContent) {
				t.Errorf("status=%d called=%t", rec.Code, called)
			}
			if tt.cookie == "old" {
				cookies := rec.Result().Cookies()
				if len(cookies) != 1 || cookies[0].MaxAge >= 0 || !cookies[0].Secure {
					t.Error("stale cookie not cleared")
				}
			}
		})
	}
}

func TestSameOrigin(t *testing.T) {
	for origin, want := range map[string]int{"https://learnd.example": http.StatusNoContent, "https://evil.example": http.StatusForbidden} {
		req := httptest.NewRequest(http.MethodPost, "http://learnd.example/login", nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		called := false
		SameOrigin(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusNoContent)
		})).ServeHTTP(rec, req)
		if rec.Code != want || called != (want == http.StatusNoContent) {
			t.Errorf("origin %s: status=%d, want %d, called=%t", origin, rec.Code, want, called)
		}
	}
}
