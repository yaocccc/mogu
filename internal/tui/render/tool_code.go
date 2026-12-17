package render

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render/tooldata"
)

// visualWrap never splits a grapheme or emits an over-wide terminal row. A
// double-width grapheme cannot fit a one-cell viewport: show one replacement
// glyph there, retaining the original source in the session projection.
func visualWrap(s string, width int) []string {
	width = max(1, width)
	rows := strings.Split(ansi.Hardwrap(s, width, true), "\n")
	for i, row := range rows {
		if ansi.StringWidth(row) <= width {
			continue
		}
		var out strings.Builder
		g := uniseg.NewGraphemes(ansi.Strip(row))
		for g.Next() {
			part := Variant(g.Width() > width, "�", g.Str())
			out.WriteString(part)
		}
		rows[i] = out.String()
	}
	return rows
}
func visualDim(theme config.Theme) string {
	return cmp.Or(theme.Dim, theme.Muted)
}
func cleanCode(source string) string {
	tabs := strings.Count(source, "\t")
	if tabs == 0 {
		return Clean(source)
	}
	source = strings.Map(func(r rune) rune {
		if r == '\t' {
			return r
		}
		return cleanRune(r)
	}, stripCommands(source))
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
	source = cleanCode(source)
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
	styles := make(map[string]ansi.Style)
	var rows []string
	var line strings.Builder
	for token := iterator(); token != chroma.EOF; token = iterator() {
		color := visualTokenColor(token.Type, theme)
		style, ok := styles[color]
		if !ok {
			if fg := lipgloss.Color(color); fg != (lipgloss.NoColor{}) {
				style = style.ForegroundColor(fg)
			}
			styles[color] = style
		}
		for rest := token.Value; ; {
			part, tail, more := strings.Cut(rest, "\n")
			line.WriteString(style.Styled(part))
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

// codeRows uses source line numbers, not terminal rows. Wrapped continuations
// retain an empty gutter; replacement previews pass zero for relative numbering.
func codeRows(source, path, language string, start, width int, theme config.Theme) []string {
	source = cleanCode(source)
	if source == "" {
		return visualWrap(paint("(empty)", visualDim(theme)), width)
	}
	source = strings.TrimSuffix(source, "\n")
	rows := highlightedLines(source, path, language, theme)
	// Lexer-added trailing newlines are not part of the saved source.
	expected := strings.Count(source, "\n") + 1
	if len(rows) > expected {
		rows = rows[:expected]
	}
	if len(rows) == 0 {
		rows = []string{""}
	}
	if start < 1 {
		start = 1
	}
	digits := len(strconv.Itoa(start + len(rows) - 1))
	gutter := digits + 3
	var out []string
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
func diffCounts(diff string) (added, removed int) {
	for kind := range tooldata.DiffLines(diff) {
		switch kind {
		case '+':
			added++
		case '-':
			removed++
		}
	}
	return
}
func diffRows(diff string, width int, theme config.Theme) []string {
	var out []string
	for kind, line := range tooldata.DiffLines(cleanCode(diff)) {
		color := theme.Text
		switch kind {
		case '@':
			color = theme.Accent
		case '+':
			color = theme.Success
		case '-':
			color = theme.Error
		case '.':
			color = visualDim(theme)
		}
		out = append(out, visualWrap(paint(line, color), width)...)
	}
	return out
}

// StyledLines wraps trusted styled text using the same cell-safe rules as tools.
func StyledLines(text, color string, width int) []string {
	return visualWrap(paint(text, color), width)
}
