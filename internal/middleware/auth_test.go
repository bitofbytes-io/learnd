package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAuth(t *testing.T) {
	const origin = "http://learnd.example"
	for _, tt := range []struct {
		name, bearer, cookie, origin, site, referer string
		status                                      int
	}{
		{name: "bearer without origin", bearer: "Bearer secret", status: http.StatusNoContent},
		{name: "bad bearer takes precedence", bearer: "Bearer wrong", cookie: "secret", origin: origin, status: http.StatusUnauthorized},
		{name: "missing origin", cookie: "secret", status: http.StatusForbidden},
		{name: "same origin", cookie: "secret", origin: origin, status: http.StatusNoContent},
		{name: "foreign origin", cookie: "secret", origin: "https://other.example", status: http.StatusForbidden},
		{name: "same origin metadata", cookie: "secret", site: "same-origin", status: http.StatusNoContent},
		{name: "cross-site metadata", cookie: "secret", origin: origin, site: "cross-site", status: http.StatusForbidden},
		{name: "same origin referer", cookie: "secret", referer: origin + "/reports", status: http.StatusNoContent},
		{name: "foreign referer", cookie: "secret", referer: "https://other.example/", status: http.StatusForbidden},
		{name: "stale cookie", cookie: "old", origin: origin, status: http.StatusSeeOther},
		{name: "no credentials", origin: origin, status: http.StatusSeeOther},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, origin+"/api/entries", nil)
			req.Header.Set("Authorization", tt.bearer)
			req.Header.Set("Origin", tt.origin)
			req.Header.Set("Sec-Fetch-Site", tt.site)
			req.Header.Set("Referer", tt.referer)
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
