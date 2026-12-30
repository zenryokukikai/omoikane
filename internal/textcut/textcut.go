// Package textcut shortens text without splitting a character.
package textcut

import "unicode/utf8"

// Runes keeps at most n characters and marks the cut with "…". Use it
// for anything a person reads.
func Runes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// Bytes keeps at most n bytes, dropping a character that would be split.
// Use it where the limit is a size.
func Bytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
