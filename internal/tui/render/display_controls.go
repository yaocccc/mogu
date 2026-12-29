package render

import (
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func (l *displayLayout) indent(depth int) string {
	return strings.Repeat(" ", min(depth*2, max(0, l.width-4)))
}

func (l *displayLayout) target(start int, b PluginButton) {
	for y := start; y < len(l.Lines); y++ {
		line := strings.TrimLeft(l.Lines[y], " ")
		b.Y, b.X, b.Width = y, len(l.Lines[y])-len(line), ansi.StringWidth(line)
		if b.Width > 0 {
			l.Buttons = append(l.Buttons, b)
		}
	}
}

func (l *displayLayout) leaf(start int, id string, a *view.DisplayAction) {
	if l.state != nil && validAction(a) {
		l.target(start, PluginButton{Path: id, ActionID: a.ID, Label: oneLine(a.Label)})
	}
}

func (l *displayLayout) button(depth int, id string, a *view.DisplayAction, label string, checked *bool) {
	if validAction(a) {
		label = a.Label
	}
	if label = oneLine(label); label == "" {
		return
	}
	label = "[" + label + "]"
	if checked != nil {
		label = Variant(*checked, "✓ ", "☐ ") + label
	}
	start := len(l.Lines)
	l.addLines(depth, false, accent(label))
	l.leaf(start, id, a)
}

// Header controls never include nested content. A checkbox may have a
// trailing hover icon; other secondary actions use their explicit labels.
func (l *displayLayout) actionRow(r view.DisplayRow, depth int, id string) {
	start := len(l.Lines)
	indent := l.indent(depth)
	r.Meta = appendTimer(slices.Clip(r.Meta), l.timer(r.Timer), len(r.Marker)+len(r.Hint) > 0)
	rows, btn := pluginActionRows(id, r, l.width-len(indent), l.theme, l.compact)
	if r.Checked != nil && btn.Width > 0 {
		// Include the indent so a nested row highlights and reveals its
		// trailing control just like a top-level checkbox.
		btn.Width += len(indent)
	} else {
		btn.X += len(indent)
	}
	for i, row := range rows {
		if btn.Width > 0 && (i == btn.Y || r.Checked != nil) {
			hit := btn
			hit.Y = len(l.Lines)
			l.Buttons = append(l.Buttons, hit)
		}
		l.Lines = append(l.Lines, indent+row)
	}
	l.markLive(r.Timer, start)
	if btn.DeleteActionID == "" {
		l.secondary(r, depth, id)
	}
	l.blocks(r.Blocks, depth+1, id)
}

func (l *displayLayout) secondary(r view.DisplayRow, depth int, id string) {
	for i := range r.Actions {
		a := &r.Actions[i]
		if !validAction(a) || r.Action != nil && a.ID == r.Action.ID {
			continue
		}
		start := len(l.Buttons)
		l.button(depth+1, id, a, "", nil)
		for j := start; j < len(l.Buttons); j++ {
			l.Buttons[j].secondary = true
		}
	}
}

func (l *displayLayout) tabs(tabs []view.DisplayTab, depth int, id string) {
	if len(tabs) == 0 {
		return
	}
	active := 0
	if l.state != nil {
		for i, t := range tabs {
			if displayKey(i, t.Key) == l.state.Tabs[id] {
				active = i
				break
			}
		}
	}
	indent := l.indent(depth)
	width := l.width - len(indent)
	line := indent
	for i, t := range tabs {
		label := fit("["+oneLine(t.Title)+"]", width)
		w := ansi.StringWidth(label)
		if ansi.StringWidth(line)+w > l.width {
			l.Lines = append(l.Lines, line)
			line = indent
		}
		if l.state != nil {
			l.Buttons = append(l.Buttons, PluginButton{Path: id, Tab: displayKey(i, t.Key), Label: oneLine(t.Title), Y: len(l.Lines), X: ansi.StringWidth(line), Width: w})
		}
		line += paint(label, Variant(i == active, l.theme.Accent, l.theme.Muted))
	}
	l.Lines = append(l.Lines, line)
	l.blocks(tabs[active].Blocks, depth, id+"/"+displayKey(active, tabs[active].Key))
}

func displayTable(table [][]string, width int, th config.Theme) []string {
	return layoutTable(table, width, th, func(value string, width int) []string {
		return visualWrap(Clean(value), width)
	})
}

// layoutTable wraps within columns. When even short labels would become
// vertical text, stack each record under its column labels instead.
func layoutTable(table [][]string, width int, th config.Theme, wrapCell func(string, int) []string) []string {
	cols := 0
	for _, row := range table {
		cols = max(cols, len(row))
	}
	if cols == 0 || width < 1 {
		return nil
	}
	var rows []string
	cell := (width - (cols-1)*3) / cols
	if cell < 5 {
		add := func(text, color string) {
			for _, line := range wrapCell(text, width) {
				rows = append(rows, paint(line, color))
			}
		}
		if len(table) == 1 {
			for _, label := range table[0] {
				add(label, th.Accent)
			}
		}
		for _, row := range table[1:] {
			for i, value := range row {
				add(at(table[0], i), th.Accent)
				add(value, th.Text)
			}
			rows = append(rows, "")
		}
		return rows
	}
	for i, row := range table {
		cells := make([][]string, cols)
		height := 1
		for j, value := range row {
			cells[j] = wrapCell(value, cell)
			height = max(height, len(cells[j]))
		}
		for y := range height {
			parts := make([]string, cols)
			for j, lines := range cells {
				s := at(lines, y)
				parts[j] = s + strings.Repeat(" ", max(0, cell-ansi.StringWidth(s)))
			}
			line := strings.Join(parts, " │ ")
			rows = append(rows, pluginStyle{theme: th, heading: i == 0}.paint(line, view.PluginSpan{}))
		}
		if i == 0 {
			rows = append(rows, paint(strings.Repeat("─", width), th.Border))
		}
	}
	return rows
}
