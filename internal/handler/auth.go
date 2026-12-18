package handler

import (
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"github.com/drywaters/learnd/internal/metrics"
	"github.com/drywaters/learnd/internal/middleware"
	"github.com/drywaters/learnd/internal/ui/pages"
)

// AuthHandler handles authentication
type AuthHandler struct {
	apiToken      string
	secureCookies bool
}

// NewAuthHandler creates a new AuthHandler
func NewAuthHandler(apiToken string, secureCookies bool) *AuthHandler {
	return &AuthHandler{
		apiToken:      apiToken,
		secureCookies: secureCookies,
	}
}

// LoginPage renders the login page
func (h *AuthHandler) LoginPage(w http.ResponseWriter, r *http.Request) {
	// If already authenticated via valid cookie, redirect to home
	if cookie, err := r.Cookie(middleware.SessionCookieName); err == nil && middleware.TokenMatches(cookie.Value, h.apiToken) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	errorType := r.URL.Query().Get("error")
	redirectURL := r.URL.Query().Get("redirect")
	if err := pages.LoginPage(errorType, redirectURL).Render(r.Context(), w); err != nil {
		slog.Warn("response render stopped", "error", err)
		return
	}
}

// Login handles the login form submission
func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	reject := func(reason string) {
		slog.Info("login failed", "reason", reason)
		metrics.LoginFailure(reason)
		http.Redirect(w, r, "/login?error="+reason, http.StatusSeeOther)
	}
	if err := r.ParseForm(); err != nil {
		reject(metrics.ReasonInvalidRequest)
		return
	}
	apiKey := r.FormValue("api_key")
	if apiKey == "" {
		reject(metrics.ReasonMissingKey)
		return
	}
	if !middleware.TokenMatches(apiKey, h.apiToken) {
		reject(metrics.ReasonInvalidKey)
		return
	}

	middleware.SetSessionCookie(w, h.apiToken, h.secureCookies)

	// Redirect to the original URL if provided, otherwise home
	redirectURL := r.FormValue("redirect")
	if redirectURL == "" || !isValidRedirect(redirectURL) {
		redirectURL = "/"
	}
	slog.Info("login successful", "redirect_to", sanitizeRedirectForLog(redirectURL))
	http.Redirect(w, r, redirectURL, http.StatusSeeOther)
}

// isValidRedirect checks that the redirect URL is safe (relative path only)
func isValidRedirect(rawURL string) bool {
	if strings.ContainsAny(rawURL, "\\") || strings.IndexFunc(rawURL, unicode.IsControl) >= 0 {
		return false
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" || parsed.Opaque != "" {
		return false
	}
	path := parsed.Path
	return strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") &&
		!strings.Contains(path, "\\") && strings.IndexFunc(path, unicode.IsControl) < 0
}

func sanitizeRedirectForLog(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Path == "" {
		return "/"
	}
	return parsed.Path
}

// Logout clears the session cookie
func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	middleware.SetSessionCookie(w, "", h.secureCookies)
	slog.Info("logout")
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
