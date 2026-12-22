package render

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
	"github.com/yaocccc/mogu/internal/tui/config"
)

// visualWrap never splits a grapheme or emits an over-wide terminal row. A
// double-width grapheme cannot fit a one-cell viewport: show one replacement
// glyph there, retaining the original source in the session projection.
func visualWrap(s string, width int) []string {
	width = max(1, width)
	if len(s) <= width {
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

func highlightClean(source, path, language string, theme config.Theme) []string {
	var lexer chroma.Lexer
	switch {
	case len(source) > 256<<10:
		return strings.Split(source, "\n")
	case language == "":
		lexer = lexers.Match(path)
	default:
		lexer = lexers.Get(language)
	}
	if lexer == nil {
		return strings.Split(source, "\n")
	}
	iterator, err := chroma.Coalesce(lexer).Tokenise(nil, source)
	if err != nil {
		return strings.Split(source, "\n")
	}
	// Tokens are already clean. Reuse the theme's foreground styles rather
	// than running the full Lip Gloss layout pipeline for every fragment.
	styles := make(map[string]string)
	var rows []string
	var line strings.Builder
	for token := iterator(); token != chroma.EOF; token = iterator() {
		color := visualTokenColor(token.Type, theme)
		style, ok := styles[color]
		if !ok {
			if fg := foreground(color); len(fg) != 0 {
				style = fg.String()
			}
			styles[color] = style
		}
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
