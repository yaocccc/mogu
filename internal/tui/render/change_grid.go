package render

import (
	"cmp"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

type changeLine struct {
	kind     byte
	text     string
	styled   string
	old, new int
}

const changeContentWidth = 100

var changeHunk = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@`)
var changeNumber = regexp.MustCompile(`^(\d+) (.*)$`)

// Recorded diffs carry explicit line numbers; unified diffs carry hunk
// coordinates. Unnumbered replacement previews deliberately have no numbers.
func parseChangeLines(diff string, recorded bool) []changeLine {
	var out []changeLine
	old, next := 0, 0
	inHunk := false
	for s := range strings.SplitSeq(strings.TrimSuffix(cleanCode(diff), "\n"), "\n") {
		if strings.HasPrefix(s, "diff ") {
			inHunk = false
			old, next = 0, 0
		}
		if m := changeHunk.FindStringSubmatch(s); m != nil {
			old, _ = strconv.Atoi(m[1])
			next, _ = strconv.Atoi(m[2])
			inHunk = true
			out = append(out, changeLine{kind: '@', text: s})
			continue
		}
		if s == "" || (recorded && !inHunk && (strings.HasPrefix(s, "--- ") || strings.HasPrefix(s, "+++ "))) || !strings.ContainsRune(" +-", rune(s[0])) {
			out = append(out, changeLine{kind: '@', text: s})
			continue
		}
		c := changeLine{kind: s[0], text: s[1:]}
		if !inHunk {
			old, next = 0, 0
			if m := changeNumber.FindStringSubmatch(c.text); recorded && m != nil {
				old, _ = strconv.Atoi(m[1])
				next, c.text = old, m[2]
			}
		}
		if c.kind != '+' {
			c.old = old
			old++
		}
		if c.kind != '-' {
			c.new = next
			next++
		}
		out = append(out, c)
	}
	return out
}

func changeCell(c *changeLine, number, width, digits int, theme config.Theme) string {
	if c == nil {
		return ""
	}
	color, bar := visualDim(theme), " "
	if c.kind == '+' {
		color, bar = theme.Success, "▌"
	}
	if c.kind == '-' {
		color, bar = theme.Error, "▌"
	}
	text := c.styled
	gutter := digits + 5
	if width < gutter+3 {
		return fit(paint(string(c.kind), color)+text, width)
	}
	num := ""
	if number > 0 {
		num = strconv.Itoa(number)
	}
	return paint(bar+fmt.Sprintf(" %*s", digits, num), color) + paint(" │ ", visualDim(theme)) + fit(text, width-gutter)
}

func changeGrid(diff, path string, width int, theme config.Theme, recorded bool) []string {
	width = max(1, min(width, changeContentWidth))
	lines := parseChangeLines(diff, recorded)
	// Highlight each side in one pass, preserving multiline lexical state.
	for _, side := range []byte{'-', '+'} {
		var source []string
		var indices []int
		for i, c := range lines {
			if c.kind == side || c.kind == ' ' {
				source = append(source, c.text)
				indices = append(indices, i)
			}
		}
		styled := highlightClean(strings.Join(source, "\n"), path, "", theme)
		for i, index := range indices {
			lines[index].styled = lines[index].text
			if i < len(styled) {
				lines[index].styled = styled[i]
			}
		}
	}
	digits := 1
	for _, c := range lines {
		digits = max(digits, len(strconv.Itoa(max(c.old, c.new))))
	}
	split := width >= 72
	mode := Variant(split, "split", "unified")
	added, removed := 0, 0
	for _, c := range lines {
		if c.kind == '+' {
			added++
		}
		if c.kind == '-' {
			removed++
		}
	}
	out := []string{fit(paint(fmt.Sprintf("↳ diff +%d -%d %s", added, removed, mode), visualDim(theme)), width)}
	out = append(out, paint(strings.Repeat("─", max(1, width)), visualDim(theme)))
	left := (width - 3) / 2
	right := width - left - 3
	join := func(a, b string) string {
		return a + strings.Repeat(" ", max(0, left-ansi.StringWidth(a))) + paint(" │ ", visualDim(theme)) + b
	}
	if split {
		out = append(out, join(paint("old", visualDim(theme)), paint("new", visualDim(theme))))
	}
	pair := func(a, b *changeLine) {
		an, bn := 0, 0
		if a != nil {
			an = a.old
		}
		if b != nil {
			bn = b.new
		}
		out = append(out, join(changeCell(a, an, left, digits, theme), changeCell(b, bn, right, digits, theme)))
	}
	for i := 0; i < len(lines); {
		c := lines[i]
		if c.kind == '@' {
			out = append(out, fit(paint(c.text, visualDim(theme)), width))
			i++
			continue
		}
		if !split {
			n := Variant(c.kind == '-', c.old, c.new)
			out = append(out, changeCell(&c, n, width, digits, theme))
			i++
			continue
		}
		if c.kind == ' ' {
			pair(&c, &c)
			i++
			continue
		}
		start := i
		for i < len(lines) && lines[i].kind == '-' {
			i++
		}
		before := lines[start:i]
		start = i
		for i < len(lines) && lines[i].kind == '+' {
			i++
		}
		after := lines[start:i]
		for j := range max(len(before), len(after)) {
			var a, b *changeLine
			if j < len(before) {
				a = &before[j]
			}
			if j < len(after) {
				b = &after[j]
			}
			pair(a, b)
		}
	}
	return out
}

const (
	writtenPreviewLines      = 10
	writtenHighlightMaxLines = 200
	writtenHighlightMaxBytes = 32 << 10
)

func writtenGrid(content, path string, width int, theme config.Theme) []string {
	width = max(1, min(width, changeContentWidth))
	if content == "" {
		return []string{fit(paint("(empty content)", visualDim(theme)), width)}
	}
	trimmed := strings.TrimSuffix(strings.TrimRight(content, "\r"), "\n")
	// Count lines across the whole file, then bound cleaning and lexing to a suffix.
	total := strings.Count(trimmed, "\n") + 1
	start := max(0, total-writtenPreviewLines)
	out := []string{paint(strings.Repeat("─", width), visualDim(theme))}
	if start > 0 {
		out = append(out, fit(paint(fmt.Sprintf("… %d earlier lines hidden", start), visualDim(theme)), width))
	}
	source := cleanCode(suffixWindow(trimmed, writtenPreviewLines, writtenHighlightMaxLines, writtenHighlightMaxBytes))
	lines := strings.Split(source, "\n")
	var styled []string
	if len(source) <= writtenHighlightMaxBytes {
		styled = highlightClean(source, path, "", theme)
	}
	digits := len(strconv.Itoa(total))
	offset := max(0, len(lines)-(total-start))
	for i := offset; i < len(lines); i++ {
		c := changeLine{kind: '+', styled: lines[i]}
		if i < len(styled) {
			c.styled = styled[i]
		}
		out = append(out, changeCell(&c, start+(i-offset)+1, width, digits, theme))
	}
	return out
}

// suffixWindow returns the tail of s containing at least minLines lines and,
// while staying within maxBytes, up to maxLines lines for lexer context.
func suffixWindow(s string, minLines, maxLines, maxBytes int) string {
	start, pos := len(s), len(s)
	for lines := 1; ; lines++ {
		nl := strings.LastIndexByte(s[:pos], '\n')
		next := nl + 1 // 0 when nl < 0
		if lines > minLines && (lines > maxLines || len(s)-next > maxBytes) {
			return s[start:]
		}
		start = next
		if nl < 0 {
			return s
		}
		pos = nl
	}
}

// Prefer recorded diffs. Missing old file contents must never be read from the
// current filesystem or presented as a confirmed change to an empty file.
func changeDiffRows(item view.Item, theme config.Theme, width int) []string {
	width = max(1, min(width, changeContentWidth))
	var rows []string
	line := func(text, color string) {
		for row := range strings.SplitSeq(Clean(text), "\n") {
			rows = append(rows, fit(paint(row, color), width))
		}
	}
	if item.Error {
		line(tr(theme, "Change failed", "修改失败"), theme.Error)
		if strings.TrimSpace(item.Text) != "" {
			line(item.Text, theme.Error)
		}
		return rows
	}
	args := decodeToolMap(item.Arguments)
	path := toolStringField(args, "path")
	write := toolShortName(item.ToolName) == "write"
	if write {
		status := Variant(item.HasResult && !item.Running, "written", "writing")
		line("↳ "+status+" "+oneLine(cmp.Or(path, "(awaiting path)")), theme.Muted)
	}
	if diff := toolStringField(decodeToolMap(item.Details), "diff", "patch"); diff != "" {
		if item.Running || !item.HasResult {
			line("Diff · completion not confirmed", theme.Muted)
		}
		return append(rows, changeGrid(diff, path, width, theme, true)...)
	}
	if write {
		if content, ok := args["content"].(string); ok {
			return append(rows, writtenGrid(content, path, width, theme)...)
		}
		return rows
	}
	edits := editArguments(args)
	if len(edits) == 0 {
		line("(no recorded diff)", theme.Muted)
		return rows
	}
	line("Replacement preview · not a recorded diff", theme.Muted)
	var chunks []string
	add := func(prefix, text string) {
		if text != "" {
			text = strings.TrimSuffix(cleanCode(text), "\n")
			chunks = append(chunks, prefix+strings.ReplaceAll(text, "\n", "\n"+prefix))
		}
	}
	for i, edit := range edits {
		if i > 0 {
			chunks = append(chunks, "...")
		}
		add("-", toolStringField(edit, "oldText"))
		add("+", toolStringField(edit, "newText"))
	}
	if len(chunks) > 0 {
		rows = append(rows, changeGrid(strings.Join(chunks, "\n"), path, width, theme, false)...)
	}
	return rows
}
