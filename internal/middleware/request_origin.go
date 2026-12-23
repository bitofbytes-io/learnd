package middleware

import (
	"net/http"
	"net/url"
	"strings"
)

// RequestOrigin returns the lowercased scheme://host the browser used to reach
// the app, honoring X-Forwarded-Proto from a TLS-terminating proxy. It is
// empty when the request has no host.
func RequestOrigin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if forwardedProto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]); forwardedProto != "" {
		scheme = strings.ToLower(forwardedProto)
	}
	parsed, err := url.Parse(strings.TrimSpace(scheme + "://" + r.Host))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	return strings.ToLower(parsed.Scheme + "://" + parsed.Host)
}
