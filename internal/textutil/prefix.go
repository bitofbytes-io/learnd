// Package textutil provides helpers for text displayed or sent to providers.
package textutil

import "unicode/utf8"

// Prefix limits a UTF-8 string to at most n bytes without splitting a rune.
func Prefix(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:max(n, 0)]
}
