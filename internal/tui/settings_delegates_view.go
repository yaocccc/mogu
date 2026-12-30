package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
)

func (m *Model) delegateCatalog(p *popup, g *popupGeom, width int, spaced, current bool) []string {
	t := m.opts.Theme
	var rows []string
	for i := g.first; i < g.first+g.rows; i++ {
		if spaced {
			rows = append(rows, "")
			g.optionLines = append(g.optionLines, -1)
		}
		o := p.options[i]
		label := "  " + o.label
		if o.value == "add" {
			label = paint(o.label, t.Muted)
		}
		if current && i == p.selected {
			label = bold("› "+o.label, t.Accent)
		}
		rows = append(rows, clip(label, width))
		g.optionLines = append(g.optionLines, i)
	}
	return rows
}

// Preview, draft and input share the same field grid. Allocate content before
// spacing so short windows can lose gaps without hiding the selected field.
func (m *Model) delegateForm(p *popup, g *popupGeom, width, height int) []string {
	t := m.opts.Theme
	narrow := g.optionLeft == 3 // no catalog
	labelW := 0
	for _, o := range p.options[:4] {
		labelW = max(labelW, ansi.StringWidth(o.label))
	}
	valueX := len(formIndent) + labelW + 2
	if !narrow && width-valueX > 20 {
		valueX++
	}
	valueW := width - valueX
	g.optionRight = g.optionLeft + width
	hint, color := p.options[p.selected].hint, t.Muted
	end := g.first + g.rows
	field := p.delegateInput()
	if g.active {
		g.pluginRows = p.options[g.first:end] // stale-click check against this frame
		if field != nil && p.stash.(*daemonSettingsPage).delegate.invalid == p.options[p.selected].value {
			hint, color = m.tr("Description required", "请填写描述"), t.Error
			if p.options[p.selected].value == "name" {
				hint = m.tr("Use 1–128 ASCII letters or digits. After the first character, . _ - are also allowed.", "请输入 1–128 个英文字母或数字，非首字符也可用 . _ -。")
			}
		}
	}
	firstAction := min(end, max(g.first, 4))
	spare := height - 1 - (firstAction - g.first) // last row is the scope note
	if firstAction < end {
		spare-- // Save and Delete share one row but remain separate keyboard stops.
	}
	if hint != "" {
		// Show recovery instructions before spending rows on optional gaps.
		spare = max(0, spare-len(wrapText(hint, width-len(formIndent))))
	}
	reserve := func(n int) int {
		n = min(n, spare)
		spare -= n
		return n
	}
	stack, context := false, false
	descRows := 1
	if g.first <= 1 && end > 1 {
		stack = narrow && reserve(1) > 0
		descRows += reserve(2)
		context = reserve(1) > 0
	}
	var model []string
	if g.first <= 2 && end > 2 {
		s := p.options[2].detail
		model = wrapText(s, valueW)
		n := 1 + reserve(len(model)-1)
		if n < len(model) { // Keep the distinguishing suffix visible.
			w, tail := ansi.StringWidth(s), valueW/2
			model = model[:n]
			model[n-1] = ansi.Truncate(model[n-1], valueW-tail, "…") + ansi.Cut(s, w-tail, w)
		}
	}
	var rows []string
	add := func(i int, row string) {
		rows = append(rows, row)
		if g.active {
			g.optionLines = append(g.optionLines, i)
		} else if i < 0 {
			g.pluginRows = append(g.pluginRows, option{})
		} else {
			g.pluginRows = append(g.pluginRows, p.options[i])
		}
	}
	if !narrow && spare >= 4 {
		add(-1, "")
		spare--
	}
	for i := g.first; i < firstAction; i++ {
		if i > g.first && reserve(1) > 0 {
			add(-1, "")
		}
		o := p.options[i]
		focused := g.active && i == p.selected
		typing := focused && field != nil
		gutter, label := formIndent, paint(o.label, t.Muted)
		if focused {
			label = bold(o.label, t.Accent)
			if !typing {
				gutter = paint("▎ ", t.Accent)
			}
		}
		x, n := valueX, 1
		lines := []string{o.detail}
		switch o.value {
		case "description":
			if stack {
				add(i, gutter+label)
				label, x = "", len(formIndent)
			}
			n = descRows
			lines = wrapText(o.detail, width-x)
		case "model":
			lines, n = model, len(model)
		}
		w := width - x
		if typing {
			g.editable, g.editX, g.editY = true, g.optionLeft+x, g.optionY+len(rows)
			g.editW, g.editRows = w, n
			field.Area.SetStyles(m.editorStyles())
			field.Resize(w, n)
			lines = fitRows(strings.Split(field.View(), "\n"), w, n)
		}
		for j := range n {
			value := render.At(lines, j)
			if j == n-1 && len(lines) > n {
				value += "…"
			}
			value = clip(value, w)
			if o.value == "name" && !typing {
				value = bold(value, t.Text)
			}
			prefix := fit(gutter+label, x)
			if typing {
				prefix = fit(gutter+label, x-2) + paint("│ ", t.Accent)
			}
			add(i, prefix+value)
			label = ""
		}
		if o.value == "description" && context {
			note := m.tr("Parent only · not sent to child", "仅供父会话选择，不注入子会话。")
			if ansi.StringWidth(note) > w {
				x = len(formIndent)
			}
			if ansi.StringWidth(note) > width-x {
				note = m.tr("Parent only", "仅供父会话选择。")
			}
			add(-1, strings.Repeat(" ", x)+paint(note, t.Muted))
		}
	}
	if firstAction < end {
		if spare > 0 {
			add(-1, "")
		}
		row := ""
		for j, o := range p.options[firstAction:end] {
			color := t.Accent
			if o.value == "delete" {
				color = t.Error
			}
			if o.disabled {
				color = t.Muted
			}
			w := ansi.StringWidth(o.label) + 3
			g.actionButtons[j] = hitRect{x: g.optionLeft + ansi.StringWidth(row), y: g.optionY + len(rows), w: w}
			label := bold(o.label, color)
			if p.selected == firstAction+j {
				row += render.ActiveSessionRow(label, w, t)
			} else {
				row += "  " + label + " "
			}
			row += "   "
		}
		add(firstAction, row)
	}
	return m.delegateNotes(rows, hint, color, width, height)
}

func (m *Model) delegateNotes(rows []string, hint, color string, width, height int) []string {
	indent := formIndent
	scope := m.shortProcessHint()
	if width < len(indent)+ansi.StringWidth(scope) {
		indent = ""
	}
	width -= len(indent)
	var lines []string
	if hint != "" {
		lines = wrapText(hint, width)
	}
	room := height - len(rows) - 1
	if len(lines) > room {
		lines = lines[:room]
		lines[room-1] = ansi.Truncate(lines[room-1]+"…", width, "…")
	}
	for len(rows)+len(lines) < height-1 {
		rows = append(rows, "")
	}
	for _, s := range lines {
		rows = append(rows, indent+paint(s, color))
	}
	return append(rows, indent+paint(scope, m.opts.Theme.Muted))
}
