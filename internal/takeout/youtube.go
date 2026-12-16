// Package takeout parses supported Google Takeout exports without fetching URLs.
package takeout

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const (
	maxHistoryBytes = 64 << 20
	maxHistoryRows  = 50_000
	maxHTMLToken    = 1 << 20
	maxLineBytes    = 8 << 10
)

// History contains importable watch events and explanations for skipped rows.
type History struct {
	Events []Event
	Issues []Issue
}

// Event is one recorded watch of a YouTube video, not proof of completion.
type Event struct {
	URL        string
	Title      string
	OccurredAt time.Time
}

// Issue identifies an unmappable row by its 1-based position in the export.
type Issue struct {
	Row    int
	Reason string
}

// ParseYouTubeHistory reads the English HTML watch-history format in a Google
// Takeout export. Row errors are reported separately; file errors return no
// events. Results preserve the source ordering within each collection.
func ParseYouTubeHistory(r io.Reader) (History, error) {
	limited := &io.LimitedReader{R: r, N: maxHistoryBytes + 1}
	tokens := html.NewTokenizer(limited)
	tokens.SetMaxBuf(maxHTMLToken)

	var p historyParser
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			if limited.N == 0 {
				return History{}, errors.New("YouTube watch history exceeds the 64 MiB file limit")
			}
			if err := tokens.Err(); !errors.Is(err, io.EOF) {
				return History{}, fmt.Errorf("could not read YouTube watch history HTML: %w", err)
			}
			if p.outerDepth != 0 {
				return History{}, errors.New("YouTube watch history HTML ends inside an activity row")
			}
			if !p.hasActivity {
				return History{}, errors.New("not a recognized YouTube watch history HTML file")
			}
			return p.history, nil
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			p.tag(tokens.Token())
			if p.rowNumber > maxHistoryRows {
				return History{}, errors.New("YouTube watch history exceeds the 50,000-row limit")
			}
		case html.TextToken:
			if p.contentDepth != 0 && p.ignoredTag == "" {
				p.row.text(tokens.Text())
			}
		}
	}
}

type historyParser struct {
	history                         History
	row                             activityRow
	depth, outerDepth, contentDepth int
	rowNumber                       int
	hasActivity, hasContent         bool
	ignoredTag                      string
	ignoredDepth                    int
}

func (p *historyParser) tag(t html.Token) {
	// None of these elements represents visible activity in a Takeout export.
	if p.ignoredTag != "" {
		if t.Data == p.ignoredTag {
			if t.Type == html.StartTagToken {
				p.ignoredDepth++
			} else if t.Type == html.EndTagToken {
				p.ignoredDepth--
				if p.ignoredDepth == 0 {
					p.ignoredTag = ""
				}
			}
		}
		return
	}
	if t.Type == html.StartTagToken && (t.Data == "script" || t.Data == "style" || t.Data == "template") {
		p.ignoredTag, p.ignoredDepth = t.Data, 1
		return
	}

	if t.Data == "div" {
		switch t.Type {
		case html.StartTagToken:
			p.depth++
			classes := attr(t, "class")
			if p.outerDepth == 0 && hasClass(classes, "outer-cell") {
				p.outerDepth = p.depth
				p.rowNumber++
			} else if p.outerDepth != 0 && !p.hasContent && hasClass(classes, "content-cell") {
				p.hasActivity, p.hasContent = true, true
				p.contentDepth = p.depth
			} else if p.contentDepth != 0 {
				p.row.endLine()
			}
		case html.EndTagToken:
			if p.contentDepth != 0 {
				p.row.endLine()
				if p.depth == p.contentDepth {
					p.contentDepth = 0
				}
			}
			if p.outerDepth != 0 && p.depth == p.outerDepth {
				p.finishRow()
			}
			if p.depth > 0 {
				p.depth--
			}
		}
		return
	}
	if p.contentDepth == 0 {
		return
	}
	switch t.Data {
	case "a":
		if t.Type == html.StartTagToken {
			p.row.startLink(attr(t, "href"))
		} else if t.Type == html.EndTagToken {
			p.row.endLink()
		}
	case "br", "p", "li":
		p.row.endLine()
	}
}

func (p *historyParser) finishRow() {
	e, reason := p.row.event, p.row.reason
	switch {
	case reason != "":
	case e.URL == "":
		reason = "No recognizable watch activity in this row."
	case e.OccurredAt.IsZero():
		reason = "Watch time is missing or uses an unsupported format or time zone."
	}
	if reason == "" {
		p.history.Events = append(p.history.Events, e)
	} else {
		p.history.Issues = append(p.history.Issues, Issue{Row: p.rowNumber, Reason: reason})
	}
	p.outerDepth, p.hasContent, p.row = 0, false, activityRow{}
}

func attr(t html.Token, name string) string {
	for _, a := range t.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

func hasClass(attr, class string) bool {
	for _, word := range strings.Fields(attr) {
		if word == class {
			return true
		}
	}
	return false
}

type activityRow struct {
	event         Event
	reason        string
	started       bool
	line          strings.Builder
	lineTruncated bool
	linkSeen      bool
	linkOpen      bool
	linkStart     int
	linkEnd       int
	linkHref      string
}

func (r *activityRow) text(text []byte) {
	if r.line.Len()+len(text) > maxLineBytes {
		r.lineTruncated = true
	}
	if !r.lineTruncated {
		r.line.Write(text)
	}
}

func (r *activityRow) startLink(href string) {
	if !r.linkSeen {
		r.linkSeen, r.linkOpen = true, true
		r.linkStart, r.linkHref = r.line.Len(), href
	}
}

func (r *activityRow) endLink() {
	if r.linkOpen {
		r.linkEnd = r.line.Len()
		r.linkOpen = false
	}
}

func (r *activityRow) endLine() {
	r.endLink()
	text := r.line.String()
	normalized := normalizeSpace(text)
	switch {
	case !r.started && (normalized != "" || r.linkSeen || r.lineTruncated):
		r.started = true
		r.readActivityLine(text, normalized)
	case r.event.URL != "" && r.event.OccurredAt.IsZero() && !r.linkSeen && !r.lineTruncated && normalized != "":
		r.event.OccurredAt = parseHistoryTime(normalized)
	}
	r.line.Reset()
	r.lineTruncated, r.linkSeen = false, false
	r.linkHref = ""
}

func (r *activityRow) readActivityLine(raw, normalized string) {
	switch {
	case r.lineTruncated:
		r.reason = "Watch activity line is too long."
	case normalized == "Watched" || strings.HasPrefix(normalized, "Watched ") ||
		(r.linkSeen && normalizeSpace(raw[:r.linkStart]) == "Watched"):
		if r.linkSeen && normalizeSpace(raw[:r.linkStart]) == "Watched" {
			if canonical, ok := CanonicalYouTubeURL(r.linkHref); ok {
				r.event.URL = canonical
				label := normalizeSpace(raw[r.linkStart:r.linkEnd])
				if !isURLTitle(label) {
					// PostgreSQL text does not allow literal NULs or invalid UTF-8.
					r.event.Title = strings.ToValidUTF8(strings.ReplaceAll(label, "\x00", "\uFFFD"), "\uFFFD")
				}
				return
			}
		}
		r.reason = "Watch has no supported video link (the video may be deleted or unavailable)."
	case normalized == "Searched" || strings.HasPrefix(normalized, "Searched "):
		r.reason = "Search activity is not a video watch."
	default:
		r.reason = "Activity is not a recognized YouTube video watch."
	}
}

func normalizeSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

func isURLTitle(label string) bool {
	if strings.ContainsRune(label, ' ') {
		return false
	}
	low := strings.ToLower(label)
	return strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "http://") ||
		strings.HasPrefix(low, "//") || strings.HasPrefix(low, "www.youtube.com/") ||
		strings.HasPrefix(low, "youtube.com/") || strings.HasPrefix(low, "m.youtube.com/") ||
		strings.HasPrefix(low, "music.youtube.com/") || strings.HasPrefix(low, "youtu.be/")
}

// CanonicalYouTubeURL returns the canonical watch URL for a supported video
// link. It never follows redirects, uses DNS, or keeps tracking parameters.
func CanonicalYouTubeURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawPath != "" {
		return "", false
	}

	var id string
	switch strings.ToLower(u.Host) {
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
		switch {
		case u.Path == "/watch":
			query, err := url.ParseQuery(u.RawQuery)
			if err != nil || len(query["v"]) != 1 {
				return "", false
			}
			id = query["v"][0]
		case strings.HasPrefix(u.Path, "/shorts/"):
			id = strings.TrimPrefix(u.Path, "/shorts/")
		case strings.HasPrefix(u.Path, "/live/"):
			id = strings.TrimPrefix(u.Path, "/live/")
		}
	case "youtu.be":
		id = strings.TrimPrefix(u.Path, "/")
	}
	if len(id) != 11 {
		return "", false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return "", false
		}
	}
	return "https://www.youtube.com/watch?v=" + id, true
}

var zoneOffsets = map[string]int{
	"UTC": 0, "GMT": 0,
	"EST": -5 * 60, "EDT": -4 * 60,
	"CST": -6 * 60, "CDT": -5 * 60,
	"MST": -7 * 60, "MDT": -6 * 60,
	"PST": -8 * 60, "PDT": -7 * 60,
	"AKST": -9 * 60, "AKDT": -8 * 60, "HST": -10 * 60,
	"BST": 60, "CET": 60, "CEST": 2 * 60, "EET": 2 * 60, "EEST": 3 * 60,
	"JST": 9 * 60, "KST": 9 * 60,
	"AWST": 8 * 60, "AEST": 10 * 60, "AEDT": 11 * 60, "ACST": 9*60 + 30, "ACDT": 10*60 + 30,
	"NZST": 12 * 60, "NZDT": 13 * 60,
}

var historyTimeLayouts = [...]string{
	"Jan 2, 2006, 3:04:05 PM", "Jan 2, 2006 3:04:05 PM",
	"January 2, 2006, 3:04:05 PM", "January 2, 2006 3:04:05 PM",
	"Jan 2, 2006, 15:04:05", "2 Jan 2006, 15:04:05", "2 January 2006, 15:04:05",
}

func parseHistoryTime(text string) time.Time {
	i := strings.LastIndexByte(text, ' ')
	if i < 0 {
		return time.Time{}
	}
	label := text[i+1:]
	minutes, known := zoneOffsets[label]
	if !known {
		minutes, known = explicitZoneOffset(label)
		if !known {
			return time.Time{}
		}
	}
	zone := time.FixedZone(label, minutes*60)
	for _, layout := range historyTimeLayouts {
		if at, err := time.ParseInLocation(layout, text[:i], zone); err == nil {
			return at
		}
	}
	return time.Time{}
}

func explicitZoneOffset(label string) (int, bool) {
	// Some English exports spell out the offset, e.g. GMT+05:30 or GMT-4.
	if !(strings.HasPrefix(label, "GMT") || strings.HasPrefix(label, "UTC")) || len(label) < 5 {
		return 0, false
	}
	sign := label[3]
	if sign != '+' && sign != '-' {
		return 0, false
	}
	h, m, hasMinutes := strings.Cut(label[4:], ":")
	hours, ok := twoDigits(h, 1)
	if !ok || hours > 14 {
		return 0, false
	}
	minutes := 0
	if hasMinutes {
		minutes, ok = twoDigits(m, 2)
		if !ok || minutes > 59 || (hours == 14 && minutes > 0) {
			return 0, false
		}
	}
	offset := hours*60 + minutes
	if sign == '-' {
		offset = -offset
	}
	return offset, true
}

func twoDigits(s string, minLen int) (int, bool) {
	if len(s) < minLen || len(s) > 2 || strings.Trim(s, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}
