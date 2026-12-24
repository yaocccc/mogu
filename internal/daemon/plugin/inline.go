package plugin

import (
	"strings"
	"unicode"
	"unicode/utf8"

	lua "github.com/yuin/gopher-lua"
)

// Span is display data. Text is always literal, including in code spans.
type Span struct {
	Text      string `json:"text"`
	Tone      string `json:"tone,omitempty"`
	Bold      bool   `json:"bold,omitempty"`
	Italic    bool   `json:"italic,omitempty"`
	Underline bool   `json:"underline,omitempty"`
	Strike    bool   `json:"strike,omitempty"`
	Code      bool   `json:"code,omitempty"`
}

const maxInlineSpans = 64

func inlineTone(t *lua.LTable, fallback string) (string, bool) {
	raw := t.RawGetString("tone")
	if raw == lua.LNil || raw == lua.LString("") {
		return fallback, true
	}
	tone, _ := raw.(lua.LString)
	switch tone {
	case "default", "muted", "dim", "accent", "success", "warning", "danger":
		return string(tone), true
	}
	return "", false
}

func inlineText(v lua.LValue, limit int, multiline bool) (string, bool) {
	s, ok := v.(lua.LString)
	return string(s), ok && validText(string(s), limit) && (multiline || !strings.ContainsAny(string(s), "\n\t\u2028\u2029"))
}

// readInline accepts exactly one source.
func readInline(t *lua.LTable, limit int, multiline bool) (string, []Span, bool) {
	plain, md, raw := t.RawGetString("text"), t.RawGetString("markdown"), t.RawGetString("spans")
	tone, ok := inlineTone(t, "")
	if !ok {
		return "", nil, false
	}
	if plain != lua.LNil {
		s, ok := inlineText(plain, limit, multiline)
		if !ok || md != lua.LNil || raw != lua.LNil {
			return "", nil, false
		}
		if s != "" && tone != "" {
			return s, []Span{{Text: s, Tone: tone}}, true
		}
		return s, nil, true
	}
	if md != lua.LNil {
		s, ok := inlineText(md, limit, multiline)
		if !ok || raw != lua.LNil {
			return "", nil, false
		}
		return inlineMarkdown(s, tone)
	}
	return readSpanList(raw, tone, limit, multiline)
}

func readSpanList(raw lua.LValue, tone string, limit int, multiline bool) (string, []Span, bool) {
	list, ok := raw.(*lua.LTable)
	if !ok {
		return "", nil, false
	}
	var text strings.Builder
	var spans []Span
	for k, v := list.Next(lua.LNil); k != lua.LNil; k, v = list.Next(k) {
		item, ok := v.(*lua.LTable)
		if !ok || k != lua.LNumber(len(spans)+1) || len(spans) >= maxInlineSpans {
			return "", nil, false
		}
		var s Span
		s.Text, ok = inlineText(item.RawGetString("text"), limit-text.Len(), multiline)
		if !ok || s.Text == "" {
			return "", nil, false
		}
		if s.Tone, ok = inlineTone(item, tone); !ok || !spanFlags(item, &s) {
			return "", nil, false
		}
		text.WriteString(s.Text)
		spans = append(spans, s)
	}
	return text.String(), spans, len(spans) != 0
}

func spanFlags(t *lua.LTable, s *Span) bool {
	for k, v := t.Next(lua.LNil); k != lua.LNil; k, v = t.Next(k) {
		if k == lua.LString("text") || k == lua.LString("tone") {
			continue
		}
		b, ok := v.(lua.LBool)
		if !ok {
			return false
		}
		switch k {
		case lua.LString("bold"):
			s.Bold = bool(b)
		case lua.LString("italic"):
			s.Italic = bool(b)
		case lua.LString("underline"):
			s.Underline = bool(b)
		case lua.LString("strike"):
			s.Strike = bool(b)
		case lua.LString("code"):
			s.Code = bool(b)
		default:
			return false
		}
	}
	return true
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

func inlineMarkdown(src, tone string) (string, []Span, bool) {
	// The only transformation is deleting ASCII delimiters, so the source
	// byte and character checks also bound the result and each fragment.
	var text strings.Builder
	text.Grow(len(src))
	var spans []Span
	var starts [maxInlineSpans]int
	var style, last byte
	for i, mark := range inlineMarks(src) {
		if mark != 0 {
			if mark != markSkip {
				style ^= mark
			}
			continue
		}
		if len(spans) == 0 || style != last {
			if len(spans) == maxInlineSpans {
				return "", nil, false
			}
			starts[len(spans)] = text.Len()
			last = style
			spans = append(spans, Span{Tone: tone, Bold: style&markBold != 0, Italic: style&markItalic != 0,
				Strike: style&markStrike != 0, Code: style&markCode != 0})
		}
		text.WriteByte(src[i])
	}
	plain := text.String()
	for i := range spans {
		end := len(plain)
		if i+1 < len(spans) {
			end = starts[i+1]
		}
		spans[i].Text = plain[starts[i]:end]
	}
	return plain, spans, true
}
