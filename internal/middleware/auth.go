package middleware

import (
	"crypto/subtle"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/drywaters/learnd/internal/metrics"
)

const SessionCookieName = "learnd_session"

// Auth middleware validates requests using either Bearer token or cookie.
// Programmatic clients (iOS Shortcuts, CLI) use Authorization: Bearer <token>.
// Browser clients use a cookie set during login.
func Auth(apiToken string, secureCookies bool) func(http.Handler) http.Handler {
	protection := http.NewCrossOriginProtection()
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Check Authorization header first (for programmatic access)
			if authHeader := r.Header.Get("Authorization"); authHeader != "" {
				if token, ok := strings.CutPrefix(authHeader, "Bearer "); ok && TokenMatches(token, apiToken) {
					next.ServeHTTP(w, r)
					return
				}
				// Invalid bearer token
				slog.Info("api authentication failed", "reason", "invalid_bearer_token", "path", r.URL.Path)
				metrics.LoginFailure(metrics.ReasonInvalidBearerToken)
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}

			// Fall back to cookie check (for browser access)
			if !allowCookieRequest(protection, r) {
				slog.Info("browser authentication failed", "reason", "cross_site_request", "path", r.URL.Path)
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}

			cookie, err := r.Cookie(SessionCookieName)
			if err != nil {
				slog.Info("browser authentication required", "path", r.URL.Path)
				redirectToLogin(w, r)
				return
			}

			if !TokenMatches(cookie.Value, apiToken) {
				// Invalid cookie, clear it and redirect
				slog.Info("browser authentication failed", "reason", "invalid_cookie", "path", r.URL.Path)
				metrics.LoginFailure(metrics.ReasonInvalidCookie)
				SetSessionCookie(w, "", secureCookies)
				redirectToLogin(w, r)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// Cookie-authenticated writes still require origin evidence. For older clients
// without fetch metadata or Origin, let net/http check the Referer host.
func allowCookieRequest(protection *http.CrossOriginProtection, r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "" && r.Header.Get("Origin") == "" {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			return true
		}
		if r.Referer() == "" {
			return false
		}
		r = r.Clone(r.Context())
		r.Header.Set("Origin", r.Referer())
	}
	return protection.Check(r) == nil
}

// SetSessionCookie issues a session or expires it when value is empty.
func SetSessionCookie(w http.ResponseWriter, value string, secure bool) {
	maxAge := 90 * 24 * 60 * 60
	if value == "" {
		maxAge = -1
	}
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- Secure is configurable for local HTTP.
		Name: SessionCookieName, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode,
	})
}

// TokenMatches performs a constant-time comparison to prevent timing attacks.
func TokenMatches(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// redirectToLogin redirects to login page, preserving the original URL
func redirectToLogin(w http.ResponseWriter, r *http.Request) {
	originalURL := r.URL.String()

	// Only add redirect param if not going to root
	loginURL := "/login"
	if originalURL != "/" {
		loginURL = "/login?redirect=" + url.QueryEscape(originalURL)
	}

	http.Redirect(w, r, loginURL, http.StatusSeeOther)
}
