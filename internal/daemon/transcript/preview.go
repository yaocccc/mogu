package transcript

import (
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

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

// Strip before clipping: a cut through an OSC title or link could expose
// control payload as visible text. The byte-oriented ANSI parser does not
// recognize Unicode C1 introducers; leave those items for the full renderer.
func previewSource(text string) string {
	if strings.IndexByte(text, 0xc2) >= 0 && strings.ContainsAny(text, "\u0090\u0098\u009b\u009d\u009e\u009f") {
		return ""
	}
	if strings.ContainsRune(text, '\x1b') {
		return ansi.Strip(text)
	}
	return text
}

// TruncatedOutput marks older stream output reclaimed by the daemon.
func TruncatedOutput(text string) string {
	return Prefix(previewSource(text), 1024) + "\n[output truncated]"
}

// DeferredPreview keeps the start of a request or the latest output. It returns
// the cost of the entire JSON field, or no preview if it would exceed room.
func DeferredPreview(role, source string, room int) (string, int) {
	const limit = 1024 - len("…")
	var text string
	switch role {
	case "user":
		text = Prefix(previewSource(source), limit)
	case "assistant", "tool", "toolResult":
		text = previewSource(source)
		if len(text) > limit {
			j := len(text) - limit
			for j < len(text) && !utf8.RuneStart(text[j]) {
				j++
			}
			text = "…" + text[j:]
		}
	default:
		return "", 0
	}
	if n := len(`,"text":`) + jsonBytes(text); text != "" && n <= room {
		return text, n
	}
	return "", 0
}
