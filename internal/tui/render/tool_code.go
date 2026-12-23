package render

import (
	"cmp"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
	"github.com/yaocccc/mogu/internal/tui/config"
)

func allLinesFit(s string, width int) bool {
	for {
		line, rest, more := strings.Cut(s, "\n")
		if len(line) > width && ansi.StringWidth(line) > width {
			return false
		}
		if !more {
			return true
		}
		s = rest
	}
}

// visualWrap never splits a grapheme or emits an over-wide terminal row. A
// double-width grapheme cannot fit a one-cell viewport: show one replacement
// glyph there, retaining the original source in the session projection.
func visualWrap(s string, width int) []string {
	width = max(1, width)
	if len(s) <= width || allLinesFit(s, width) {
		return strings.Split(s, "\n")
	}
	rows := strings.Split(ansi.Hardwrap(s, width, true), "\n")
	for _, row := range rows {
		if ansi.StringWidth(row) > width {
			return wrapClusters(s, width)
		}
	}
	return rows
}

// Retry from the original text. Hardwrap can insert a blank line before
// an oversized glyph or undercount a cluster starting with ASCII (keycaps).
func wrapClusters(s string, width int) []string {
	var out strings.Builder
	column := 0
	for part, cells := range sequences(s) {
		if cells > width {
			part, cells = "�", 1
		}
		if column+cells > width {
			out.WriteByte('\n')
			column = 0
		}
		out.WriteString(part)
		column += cells
		if part == "\n" {
			column = 0
		}
	}
	return strings.Split(out.String(), "\n")
}

func visualDim(theme config.Theme) string {
	return cmp.Or(theme.Dim, theme.Muted)
}
func cleanCode(source string) string {
	source = strings.Map(sourceRune, stripCommands(source))
	tabs := strings.Count(source, "\t")
	if tabs == 0 {
		return source
	}
	var out strings.Builder
	out.Grow(len(source) + 3*tabs)
	for {
		part, rest, tab := strings.Cut(source, "\t")
		out.WriteString(part)
		if !tab {
			return out.String()
		}
		// Only visible cells since the last tab or newline affect the stop.
		column := uniseg.StringWidth(part[strings.LastIndexByte(part, '\n')+1:])
		out.WriteString("    "[column%4:])
		source = rest
	}
}
func visualTokenColor(t chroma.TokenType, theme config.Theme) string {
	switch {
	case t.InCategory(chroma.Comment):
		return visualDim(theme)
	case t.InCategory(chroma.Keyword):
		return theme.Warning
	case t.InSubCategory(chroma.LiteralString):
		return theme.Success
	case t.InSubCategory(chroma.LiteralNumber), t == chroma.NameFunction, t == chroma.NameClass, t == chroma.NameBuiltin:
		return theme.Accent
	default:
		return theme.Text
	}
}
func highlightedLines(source, path, language string, theme config.Theme) []string {
	return highlightClean(cleanCode(source), path, language, theme)
}

type cachedLexer struct{ lexer chroma.Lexer }

var (
	lexerCacheMu sync.Mutex
	lexerCache   = make(map[string]cachedLexer)
)

func lookupLexer(path, language string) chroma.Lexer {
	var key string
	if language != "" {
		key = "lang:" + language
	} else {
		base := filepath.Base(path)
		if base == "" || base == "." || base == "/" {
			return nil
		}
		key = "file:" + base
	}
	lexerCacheMu.Lock()
	entry, ok := lexerCache[key]
	lexerCacheMu.Unlock()
	if ok {
		return entry.lexer
	}
	var lexer chroma.Lexer
	if language == "" {
		lexer = lexers.Match(filepath.Base(path))
	} else {
		lexer = lexers.Get(language)
	}
	if lexer != nil {
		lexer = chroma.Coalesce(lexer)
	}
	lexerCacheMu.Lock()
	if len(lexerCache) >= 256 {
		clear(lexerCache)
	}
	lexerCache[key] = cachedLexer{lexer: lexer}
	lexerCacheMu.Unlock()
	return lexer
}

func visualTokenSlot(t chroma.TokenType) int {
	switch {
	case t.InCategory(chroma.Comment):
		return 1
	case t.InCategory(chroma.Keyword):
		return 2
	case t.InSubCategory(chroma.LiteralString):
		return 3
	case t.InSubCategory(chroma.LiteralNumber), t == chroma.NameFunction, t == chroma.NameClass, t == chroma.NameBuiltin:
		return 4
	default:
		return 0
	}
}

func styleForColor(color string) string {
	if fg := foreground(color); len(fg) != 0 {
		return fg.String()
	}
	return ""
}

func highlightClean(source, path, language string, theme config.Theme) []string {
	if len(source) > 256<<10 {
		return strings.Split(source, "\n")
	}
	lexer := lookupLexer(path, language)
	if lexer == nil {
		return strings.Split(source, "\n")
	}
	iterator, err := lexer.Tokenise(nil, source)
	if err != nil {
		return strings.Split(source, "\n")
	}
	// Tokens are already clean. Reuse the theme's foreground styles rather
	// than running the full Lip Gloss layout pipeline for every fragment.
	styles := [5]string{
		styleForColor(theme.Text),
		styleForColor(visualDim(theme)),
		styleForColor(theme.Warning),
		styleForColor(theme.Success),
		styleForColor(theme.Accent),
	}
	var rows []string
	var line strings.Builder
	if nl := strings.IndexByte(source, '\n'); nl < 0 {
		line.Grow(min(len(source)*2, 64<<10))
	} else {
		rows = make([]string, 0, strings.Count(source, "\n")+1)
		line.Grow(min(nl*2, 4096))
	}
	for token := iterator(); token != chroma.EOF; token = iterator() {
		style := styles[visualTokenSlot(token.Type)]
		for rest := token.Value; ; {
			part, tail, more := strings.Cut(rest, "\n")
			line.WriteString(style)
			line.WriteString(part)
			if style != "" {
				line.WriteString(ansi.ResetStyle)
			}
			if !more {
				break
			}
			rows = append(rows, line.String())
			line.Reset()
			rest = tail
		}
	}
	return append(rows, line.String())
}

// highlightCleanExact drops any lexer-appended trailing newline beyond the
// original line count of an already-cleaned source string.
func highlightCleanExact(cleanSource, path, language string, theme config.Theme) []string {
	rows := highlightClean(cleanSource, path, language, theme)
	expected := strings.Count(cleanSource, "\n") + 1
	return rows[:min(len(rows), expected)]
}

// codeRows uses source line numbers, not terminal rows. Wrapped continuations
// retain an empty gutter; replacement previews pass zero for relative numbering.
func codeRows(source, path, language string, start, width int, theme config.Theme) []string {
	source = cleanCode(source)
	if source == "" {
		return visualWrap(paint("(empty)", visualDim(theme)), width)
	}
	source = strings.TrimSuffix(source, "\n")
	rows := highlightCleanExact(source, path, language, theme)
	start = max(1, start)
	digits := len(strconv.Itoa(start + len(rows) - 1))
	gutter := digits + 3
	out := make([]string, 0, len(rows))
	for i, row := range rows {
		if width < gutter+3 {
			out = append(out, visualWrap(row, width)...)
			continue
		}
		wrapped := visualWrap(row, width-gutter)
		for j, part := range wrapped {
			prefix := strings.Repeat(" ", digits) + " │ "
			if j == 0 {
				prefix = fmt.Sprintf("%*d │ ", digits, start+i)
			}
			out = append(out, paint(prefix, visualDim(theme))+part)
		}
	}
	return out
}
func diffLineColors(kind byte, theme config.Theme, dotColor string) (textColor, railColor string) {
	switch kind {
	case '@':
		return theme.Accent, theme.Accent
	case '+':
		return theme.Success, theme.Success
	case '-':
		return theme.Error, theme.Error
	case '.':
		return dotColor, theme.Muted
	default:
		return theme.Text, theme.Muted
	}
}

func diffRows(diff string, width int, theme config.Theme) []string {
	var out []string
	for kind, line := range diffLines(cleanCode(diff)) {
		color, _ := diffLineColors(kind, theme, visualDim(theme))
		out = append(out, visualWrap(paint(line, color), width)...)
	}
	return out
}

// StyledLines wraps trusted styled text using the same cell-safe rules as tools.
func StyledLines(text, color string, width int) []string {
	return visualWrap(paint(text, color), width)
}
