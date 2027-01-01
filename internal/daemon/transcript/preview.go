package transcript

import "unicode/utf8"

// Prefix clips at a UTF-8 boundary. The byte limit excludes the added ellipsis.
func Prefix(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit] + "…"
}
