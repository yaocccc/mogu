package render

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/view"
)

// Match the daemon's inline text dialect (internal/daemon/plugin/inline.go).
// Do not feed untrusted blocks to the full Markdown/link renderer.
func displayMarkdown(src string) []view.PluginSpan {
	var spans []view.PluginSpan
	var style byte
	start := 0
	appendText := func(end int) {
		if end > start {
			spans = append(spans, view.PluginSpan{Text: src[start:end], Bold: style&markBold != 0, Italic: style&markItalic != 0, Code: style&markCode != 0, Strike: style&markStrike != 0})
		}
	}
	for i, mark := range inlineMarks(src) {
		if mark == 0 {
			continue
		}
		appendText(i)
		if mark != markSkip {
			style ^= mark
		}
		start = i + 1
	}
	appendText(len(src))
	return spans
}

const (
	markItalic byte = 1 << iota
	markBold
	markStrike
	markCode
	markSkip
)

// Only matched delimiters and escapes disappear. Everything else, including
// HTML, entities, links and block syntax, is ordinary text. One pending opener
// per style keeps even malformed input linear, with no recursive parsing.
func inlineMarks(src string) []byte {
	marks := make([]byte, len(src))
	var open [markStrike + 1]int // offset + 1; zero means no opener
	var exhausted [3]bool
	for i := 0; i < len(src); {
		start, ch := i, src[i]
		i++
		if ch == '\\' && i < len(src) && strings.IndexByte("\\*~`", src[i]) >= 0 {
			marks[start] = markSkip
			i++
			continue
		}
		if ch != '*' && ch != '~' && ch != '`' {
			continue
		}
		for i < len(src) && src[i] == ch {
			i++
		}
		n := i - start
		if ch == '`' {
			// Leave fences alone. A failed search need not be repeated.
			if n <= 2 && !exhausted[n] {
				end := inlineCodeEnd(src, i, n)
				if end < 0 {
					exhausted[n] = true
				} else {
					marks[start], marks[end] = markCode, markCode
					if n == 2 {
						marks[start+1], marks[end+1] = markSkip, markSkip
					}
					i = end + n
				}
			}
			continue
		}
		before, _ := utf8.DecodeLastRuneInString(src[:start])
		after, _ := utf8.DecodeRuneInString(src[i:])
		pair := func(at int, style byte) {
			if p := open[style]; p != 0 && !unicode.IsSpace(before) {
				marks[p-1], marks[at] = style, style
				if style != markItalic {
					marks[p], marks[at+1] = markSkip, markSkip
				}
				open[style] = 0
			} else if i < len(src) && !unicode.IsSpace(after) {
				open[style] = at + 1
			}
		}
		switch {
		case ch == '~' && n == 2:
			pair(start, markStrike)
		case ch == '*' && n <= 3:
			if n >= 2 {
				pair(start, markBold)
			}
			if n != 2 {
				pair(i-1, markItalic)
			}
		}
	}
	return marks
}

func inlineCodeEnd(src string, i, width int) int {
	for i < len(src) {
		if src[i] != '`' {
			i++
			continue
		}
		start := i
		for i < len(src) && src[i] == '`' {
			i++
		}
		if i-start == width {
			return start
		}
	}
	return -1
}
