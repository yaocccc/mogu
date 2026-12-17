package render

import (
	"cmp"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render/tooldata"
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

// Recorded Pi diffs carry explicit line numbers; unified diffs carry hunk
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
		styled := highlightedLines(strings.Join(source, "\n"), path, "", theme)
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

func writtenGrid(content, path string, width int, theme config.Theme) []string {
	width = max(1, min(width, changeContentWidth))
	if content == "" {
		return []string{fit(paint("(empty content)", visualDim(theme)), width)}
	}
	source := strings.TrimSuffix(cleanCode(content), "\n")
	lines := strings.Split(source, "\n")
	styled := highlightedLines(source, path, "", theme)
	out := []string{paint(strings.Repeat("─", width), visualDim(theme))}
	start := max(0, len(lines)-10)
	if start > 0 {
		out = append(out, fit(paint(fmt.Sprintf("… %d earlier lines hidden", start), visualDim(theme)), width))
	}
	digits := len(strconv.Itoa(len(lines)))
	for i := start; i < len(lines); i++ {
		c := changeLine{kind: '+', styled: lines[i]}
		if i < len(styled) {
			c.styled = styled[i]
		}
		out = append(out, changeCell(&c, i+1, width, digits, theme))
	}
	return out
}

// Prefer recorded diffs. Missing old file contents must never be read from the
// current filesystem or presented as a confirmed change to an empty file.
func changeDiffRows(item view.Item, theme config.Theme, width int) []string {
	width = max(1, min(width, changeContentWidth))
	v := toolVisual{theme: theme, width: width}
	line := func(text, color string) {
		for row := range strings.SplitSeq(Clean(text), "\n") {
			v.rows = append(v.rows, fit(paint(row, color), width))
		}
	}
	if item.Error {
		line(tr(theme, "Change failed", "修改失败"), theme.Error)
		if strings.TrimSpace(item.Text) != "" {
			line(item.Text, theme.Error)
		}
		return v.rows
	}
	args := visualMap(item.Arguments)
	if visualName(item.ToolName) == "write" {
		status := Variant(item.HasResult && !item.Running, "written", "writing")
		path := cmp.Or(visualString(args, "path"), "(awaiting path)")
		line("↳ "+status+" "+oneLine(path), theme.Muted)
	}
	if diff := visualString(visualMap(item.Details), "diff", "patch"); diff != "" {
		if item.Running || !item.HasResult {
			line("Diff · completion not confirmed", theme.Muted)
		}
		return append(v.rows, changeGrid(diff, visualString(args, "path"), width, theme, true)...)
	}
	var lines []string
	appendLines := func(prefix, text string) {
		if text == "" {
			return
		}
		for line := range strings.SplitSeq(strings.TrimSuffix(cleanCode(text), "\n"), "\n") {
			lines = append(lines, prefix+line)
		}
	}
	if visualName(item.ToolName) == "write" {
		if content, ok := args["content"].(string); ok {
			v.rows = append(v.rows, writtenGrid(content, visualString(args, "path"), width, theme)...)
		}
	} else {
		edits := tooldata.EditArguments(args)
		if len(edits) > 0 {
			line("Replacement preview · not a recorded diff", theme.Muted)
		}
		for i, edit := range edits {
			if i > 0 {
				lines = append(lines, "...")
			}
			appendLines("-", visualString(edit, "oldText"))
			appendLines("+", visualString(edit, "newText"))
		}
	}
	if len(lines) > 0 {
		v.rows = append(v.rows, changeGrid(strings.Join(lines, "\n"), visualString(args, "path"), width, theme, false)...)
	}
	if len(v.rows) == 0 {
		line("(no recorded diff)", theme.Muted)
	}
	return v.rows
}
