package urlutil

import (
	"net/url"
	"regexp"
	"strings"
)

// CanonicalYouTubeURL returns the canonical watch URL for a supported video
// link. It never follows redirects, uses DNS, or keeps tracking parameters.
func CanonicalYouTubeURL(raw string) (string, bool) {
	id := YouTubeVideoID(raw)
	if id == "" {
		return "", false
	}
	return YouTubeWatchURL(id), true
}

func YouTubeWatchURL(id string) string { return "https://www.youtube.com/watch?v=" + id }

var videoIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{11}$`)

// YouTubeVideoID extracts a video ID from a direct video link only.
func YouTubeVideoID(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawPath != "" {
		return ""
	}

	var id string
	switch strings.ToLower(u.Host) {
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
		switch {
		case u.Path == "/watch":
			query, err := url.ParseQuery(u.RawQuery)
			if err != nil || len(query["v"]) != 1 {
				return ""
			}
			id = query["v"][0]
		default:
			kind, pathID, _ := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
			switch kind {
			case "shorts", "live", "embed":
				id = pathID
			}
		}
	case "youtu.be":
		id = strings.TrimPrefix(u.Path, "/")
	}
	if !videoIDPattern.MatchString(id) {
		return ""
	}
	return id
}
