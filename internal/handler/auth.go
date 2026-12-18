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

	target := localRedirect(r.FormValue("redirect"))
	if target == nil {
		target = &url.URL{Path: "/"}
	}
	slog.Info("login successful", "redirect_to", target.Path)
	http.Redirect(w, r, target.String(), http.StatusSeeOther) // #nosec G710 -- localRedirect rejects nonlocal and encoded authority paths.
}

// localRedirect permits only local absolute paths. Check both the submitted
// text and the decoded path to reject encoded separators and control bytes.
func localRedirect(raw string) *url.URL {
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.Contains(raw, "\\") || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" || u.Opaque != "" || strings.HasPrefix(u.Path, "//") ||
		strings.Contains(u.Path, "\\") || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 {
		return nil
	}
	return u
}

// Logout clears the session cookie
func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	middleware.SetSessionCookie(w, "", h.secureCookies)
	slog.Info("logout")
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
