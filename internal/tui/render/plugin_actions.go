package render

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

// PluginButton records the cells of a button or an actionable checklist row.
// The adjacent scroll gutter is never part of its target.
type PluginButton struct {
	CardID, ActionID string
	X, Y, Width      int
	DeleteActionID   string // optional trailing control, revealed on hover
}

func (b PluginButton) Contains(x, y int) bool {
	return b.Y == y && x >= b.X && x < b.X+b.Width
}

const taskDeletePadding = 1 // one cell on either side of ✗

// The right padding stays inside the highlight but outside both targets.
func (b PluginButton) AppendTargets(dst []PluginButton, hover bool) []PluginButton {
	if b.DeleteActionID != "" {
		b.Width -= taskDeletePadding
		if hover {
			b.Width--
			dst = append(dst, PluginButton{CardID: b.CardID, ActionID: b.DeleteActionID, X: b.X + b.Width, Y: b.Y, Width: 1})
		}
	}
	if b.ActionID != "" && b.Width > 0 {
		dst = append(dst, b)
	}
	return dst
}

// HoverRow styles just the task's cells, excluding the scrollbar and any
// adjacent Dashboard widget. The cross is outside the text's strikethrough.
func (b PluginButton) HoverRow(line string, x int, th config.Theme) string {
	if b.DeleteActionID != "" {
		col := b.Width - taskDeletePadding - 1
		line = ansi.Truncate(line, col-taskDeletePadding, "")
		color := Variant(x == b.X+col, th.Text, th.Muted)
		line += strings.Repeat(" ", max(0, col-ansi.StringWidth(line))) + paint("✗", color)
	}
	return rowHighlight(line, b.Width, th)
}

// InteractiveRows returns only fully actionable, well-formed cards.
func InteractiveRows(c view.PluginCard, enabled bool) []view.PluginAction {
	if !enabled || c.ID == "" || len(c.Actions) > 10 {
		return nil
	}
	for _, a := range c.Actions {
		if a.ID == "" || oneLine(a.Label) == "" || oneLine(a.Text) == "" || (c.Checklist || a.CanUncheck || a.DeleteActionID != "") && a.Checked == nil ||
			a.DeleteActionID == a.ID || len(a.DeleteActionID) > 64 {
			return nil
		}
	}
	return c.Actions
}

func checklist(actions []view.PluginAction) bool {
	for _, a := range actions {
		if a.Checked == nil {
			return false
		}
	}
	return len(actions) > 0
}

// Match the Web checklist even in themes whose success color is blue or gold.
func taskCheckColor(th config.Theme) string {
	if bg, ok := themeRGB(th.Background); ok && luminance(bg) >= 0.5 {
		return "#1f7d48"
	}
	return "#6fcf94"
}

// Lay out only the task text. Markers, button labels and hit targets are
// independent of both span boundaries and terminal escape lengths.
func pluginTaskRows(a view.PluginAction, width int, th config.Theme, compact bool) []string {
	text := oneLine(a.Text)
	rows := []string{text}
	if !compact {
		rows = wrap(text, width)
	}
	style := pluginStyle{theme: th, checked: a.Checked != nil && *a.Checked}
	rows = style.rows(a.Text, a.Spans, rows)
	for i, line := range rows {
		rows[i] = fit(line, width)
	}
	return rows
}

// Only strike task text. Reset before the gutter, adjacent widget or next row.
func pluginCheckRows(id string, a view.PluginAction, w int, th config.Theme, compact bool) ([]string, PluginButton) {
	mark := paint("☐", visualDim(th))
	checked := *a.Checked
	if checked {
		mark = paint("✓", taskCheckColor(th))
	}
	var button PluginButton
	if (!checked || a.CanUncheck) && w > 0 {
		button = PluginButton{CardID: id, ActionID: a.ID, Width: w}
	}
	// Reserve " ✗ " before wrapping so hovering never moves rows.
	if a.DeleteActionID != "" && w >= 6 {
		button.CardID, button.Width, button.DeleteActionID = id, w, a.DeleteActionID
		w -= 1 + 2*taskDeletePadding
	}
	if w <= 2 {
		return []string{fit(mark, w)}, button
	}
	rows := pluginTaskRows(a, w-2, th, compact)
	for i, line := range rows {
		rows[i] = mark + " " + line
		mark = " "
	}
	return rows, button
}

// The sidebar clips the task to a single line. The wider Dashboard wraps it.
func pluginActionRows(id string, a view.PluginAction, w int, th config.Theme, compact bool) ([]string, PluginButton) {
	if a.Checked != nil {
		return pluginCheckRows(id, a, w, th, compact)
	}
	label := "[" + oneLine(a.Label) + "]"
	bw := ansi.StringWidth(label)
	col := w - bw
	if col < 6 {
		return pluginTaskRows(a, w, th, true), PluginButton{}
	}
	rows := pluginTaskRows(a, col-1, th, compact)
	if len(rows) == 0 {
		return nil, PluginButton{}
	}
	rows[0] += strings.Repeat(" ", col-ansi.StringWidth(rows[0])) + paint(label, th.Accent)
	return rows, PluginButton{CardID: id, ActionID: a.ID, X: col, Width: bw}
}

func pluginWidget(c view.PluginCard, enabled bool) dashboardWidget {
	actions := InteractiveRows(c, enabled)
	icon, scope := "◇ ", ""
	// The heading and rows always describe the same validated snapshot.
	if enabled && c.Checklist && len(actions) == len(c.Actions) {
		done := 0
		for _, a := range actions {
			if *a.Checked {
				done++
			}
		}
		icon, scope = "☑ ", fmt.Sprintf("%d/%d", done, len(actions))
	}
	title := icon + oneLine(c.Title)
	return dashboardWidget{
		title: title, titleZh: title, scope: scope, scopeZh: scope,
		body: func(_ Dashboard, w int, t config.Theme) widgetBody {
			return pluginWidgetBody(c, actions, w, t)
		},
	}
}

func pluginWidgetBody(c view.PluginCard, actions []view.PluginAction, w int, th config.Theme) widgetBody {
	var b widgetBody
	if len(actions) > 0 {
		for _, a := range actions {
			rows, btn := pluginActionRows(c.ID, a, w, th, false)
			if btn.Width > 0 {
				count := 1
				if a.Checked != nil {
					count = len(rows)
				}
				for i := 0; i < count; i++ {
					btn.Y = len(b.rows) + i
					b.buttons = append(b.buttons, btn)
				}
			}
			b.rows = append(b.rows, rows...)
		}
		return b
	}
	b.rows = PluginInlineRows(c.Text, c.Spans, wrap(Clean(c.Text), w), th, false)
	for i, row := range b.rows {
		b.rows[i] = fit(row, w)
	}
	return b
}
