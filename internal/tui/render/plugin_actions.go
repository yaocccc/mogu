package render

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

// DisplayState is local to a surface; paths include the instance, block and
// (when supplied) stable row or tab keys. No local key is a wire action.
type DisplayState struct {
	ReadOnly bool // local navigation only; no published plugin actions
	Folds    map[string]bool
	Tabs     map[string]string
}

// PluginButton records cells, not escape offsets. Local controls and published
// actions are disjoint. A trailing icon is only a target while visible.
type PluginButton struct {
	CardID, ActionID, Label     string
	Path, Tab                   string
	Fold, Expanded              bool
	X, Y, Width                 int
	DeleteActionID, DeleteLabel string
	bodyWidth                   int
	state                       *DisplayState
	secondary                   bool
}

func (b PluginButton) Local() bool { return b.Fold || b.Tab != "" }

func (s *DisplayState) Activate(b PluginButton) {
	if b.Fold {
		if s.Folds == nil {
			s.Folds = make(map[string]bool)
		}
		s.Folds[b.Path] = !b.Expanded
	} else if b.Tab != "" {
		if s.Tabs == nil {
			s.Tabs = make(map[string]string)
		}
		s.Tabs[b.Path] = b.Tab
	}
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
			icon := b
			icon.ActionID, icon.Label, icon.secondary = b.DeleteActionID, b.DeleteLabel, true
			icon.X, icon.Width = b.X+b.Width, 1
			icon.DeleteActionID, icon.DeleteLabel = "", ""
			dst = append(dst, icon)
		}
	}
	if (b.ActionID != "" || b.Local()) && b.Width > 0 {
		dst = append(dst, b)
	}
	return dst
}

// HoverRow styles just the task's cells, excluding the scrollbar and any
// adjacent Dashboard widget. The cross is outside the text's strikethrough.
func (b PluginButton) HoverRow(line string, x int, th config.Theme) string {
	if b.DeleteActionID != "" {
		col := b.Width - taskDeletePadding - 1
		line = Truncate(line, col-taskDeletePadding, "")
		color := Variant(x == b.X+col, th.Text, th.Muted)
		line += strings.Repeat(" ", max(0, col-ansi.StringWidth(line))) + paint("✗", color)
	}
	return rowHighlight(line, b.Width, th)
}

func validAction(a *view.DisplayAction) bool {
	return a != nil && a.ID != "" && oneLine(a.Label) != ""
}

// Progress comes from checkboxes in the snapshot, never the fallback text.
func checklistProgress(blocks []view.DisplayBlock) (done, total int, list bool) {
	for _, b := range blocks {
		if b.Kind != "list" {
			continue
		}
		list = true
		for _, r := range b.Rows {
			if r.Checked == nil {
				return 0, 0, false
			}
			total++
			if *r.Checked {
				done++
			}
		}
	}
	return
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
func pluginTaskRows(a view.DisplayRow, width int, th config.Theme, compact bool) []string {
	marker := ""
	if len(a.Marker) > 0 {
		spans := rowMarker(a.Marker, false)
		text := spanText(spans)
		marker = PluginInlineRows(text, spans, []string{text}, th, false)[0] + " "
		if ansi.StringWidth(marker) >= width {
			return []string{fit(marker, width)}
		}
		width -= ansi.StringWidth(marker)
	}
	spans := slices.Clip(a.Spans)
	for _, extra := range [][]view.PluginSpan{a.Hint, a.Meta} {
		if len(extra) > 0 {
			spans = append(append(spans, muted("  ")), extra...)
		}
	}
	raw := spanText(spans)
	text := oneLine(raw)
	rows := []string{text}
	if !compact {
		rows = wrap(text, width)
	}
	style := pluginStyle{theme: th, checked: a.Checked != nil && *a.Checked}
	rows = style.rows(raw, spans, rows)
	for i, line := range rows {
		rows[i] = marker + fit(line, width)
		if i == 0 && marker != "" {
			marker = strings.Repeat(" ", ansi.StringWidth(marker))
		}
	}
	return rows
}

// The sidebar clips tasks; Dashboard wraps. Keep the whole checkbox row
// clickable but reserve a hover icon's cells before wrapping.
func pluginActionRows(id string, a view.DisplayRow, w int, th config.Theme, compact bool) ([]string, PluginButton) {
	btn := PluginButton{Path: id}
	if validAction(a.Action) && w > 0 {
		btn.Width, btn.ActionID, btn.Label = w, a.Action.ID, oneLine(a.Action.Label)
	}
	if a.Checked == nil {
		if btn.Width == 0 {
			return pluginTaskRows(a, w, th, compact), btn
		}
		label := "[" + btn.Label + "]"
		bw := ansi.StringWidth(label)
		col := w - bw
		if col < 6 {
			// Don't put an invisible action on the title. Move its label
			// below it and keep the hit area on the rendered control.
			rows := pluginTaskRows(a, w, th, compact)
			label = fit(label, w)
			btn.Y, btn.Width = len(rows), ansi.StringWidth(label)
			return append(rows, paint(label, th.Accent)), btn
		}
		rows := pluginTaskRows(a, col-1, th, compact)
		if len(rows) > 0 {
			rows[0] += strings.Repeat(" ", col-ansi.StringWidth(rows[0])) + paint(label, th.Accent)
			btn.X, btn.Width = col, bw
		}
		return rows, btn
	}
	mark := paint("☐", visualDim(th))
	if *a.Checked {
		mark = paint("✓", taskCheckColor(th))
	}
	if len(a.Actions) == 1 && w >= 6 {
		del := &a.Actions[0]
		if validAction(del) && del.Icon == "delete" && del.ID != btn.ActionID {
			btn.Width, btn.DeleteActionID, btn.DeleteLabel = w, del.ID, oneLine(del.Label)
			w -= 1 + 2*taskDeletePadding
		}
	}
	if w <= 2 {
		return []string{fit(mark, w)}, btn
	}
	rows := pluginTaskRows(a, w-2, th, compact)
	for i, line := range rows {
		rows[i] = mark + " " + line
		mark = " "
	}
	return rows, btn
}

func pluginWidget(c view.PluginCard, state *DisplayState) dashboardWidget {
	icon, scope := "◇ ", ""
	if done, total, list := checklistProgress(c.Blocks); state != nil && list {
		icon, scope = "☑ ", fmt.Sprintf("%d/%d", done, total)
	}
	title := icon + oneLine(c.Title)
	return dashboardWidget{
		title: title, titleZh: title, scope: scope, scopeZh: scope,
		body: func(d Dashboard, w int, t config.Theme) widgetBody {
			now := d.PluginTime
			if now.IsZero() {
				now = d.MeterTime
			}
			return pluginWidgetBody(c, state, w, t, false, now)
		},
	}
}

// Preserve local tabs, disclosures and check marks without drawing a fake
// button or mutating the shared daemon snapshot. Tool views do not use this path.
func readOnlyCardBlocks(blocks []view.DisplayBlock) []view.DisplayBlock {
	out := slices.Clone(blocks)
	for i := range out {
		b := &out[i]
		if b.Kind == "button" {
			b.Kind, b.Text = "text", b.Label
			if b.Text == "" && b.Action != nil {
				b.Text = b.Action.Label
			}
		}
		b.Action = nil
		b.Blocks = readOnlyCardBlocks(b.Blocks)
		b.Tabs = slices.Clone(b.Tabs)
		for j := range b.Tabs {
			b.Tabs[j].Blocks = readOnlyCardBlocks(b.Tabs[j].Blocks)
		}
		b.Rows = slices.Clone(b.Rows)
		for j := range b.Rows {
			r := &b.Rows[j]
			r.Action, r.Actions = nil, nil
			r.Blocks = readOnlyCardBlocks(r.Blocks)
		}
	}
	return out
}

func pluginWidgetBody(c view.PluginCard, state *DisplayState, w int, th config.Theme, compact bool, now time.Time) widgetBody {
	if state == nil || len(c.Blocks) == 0 {
		text := Clean(c.Text)
		var rows []string
		if compact {
			rows = strings.Split(text, "\n")
		} else {
			rows = wrap(text, w)
		}
		rows = PluginInlineRows(c.Text, c.Spans, rows, th, false)
		for i, row := range rows {
			rows[i] = fit(row, w)
		}
		return widgetBody{rows: rows}
	}
	if state.ReadOnly {
		c.Blocks = readOnlyCardBlocks(c.Blocks)
	}
	page := state.display(c.Blocks, th, w, strconv.Quote(c.ID), compact, now.Truncate(time.Minute), now.Unix())
	for i := range page.Buttons {
		page.Buttons[i].CardID = c.ID
		page.Buttons[i].bodyWidth = w
		page.Buttons[i].state = state
	}
	return widgetBody{rows: page.Lines, buttons: page.Buttons, liveRows: page.LiveRows}
}

// Re-resolve against the current visible branch. A drawn target can outlive
// a replacement snapshot, a changed tab, or a folded parent.
func (b PluginButton) Published(cards []view.PluginCard, state *DisplayState, th config.Theme, side bool) bool {
	if b.CardID == "" || state == nil || b.state != state || b.bodyWidth <= 0 {
		return false
	}
	for _, c := range cards {
		if c.ID != b.CardID {
			continue
		}
		body := pluginWidgetBody(c, state, b.bodyWidth, th, side, time.Now())
		for _, btn := range body.buttons {
			if btn.Path != b.Path {
				continue
			}
			for _, t := range btn.AppendTargets(nil, true) {
				if t.ActionID == b.ActionID && t.Label == b.Label && t.secondary == b.secondary && t.Tab == b.Tab && t.Fold == b.Fold && t.Expanded == b.Expanded {
					return true
				}
			}
		}
	}
	return false
}

// PluginInline renders literal plugin text, closing all styles on each line.
// It does not truncate: use ansi.Truncate on a single rendered line, or lay
// out the plain text first and use PluginInlineRows for wrapping.
func PluginInline(text string, spans []view.PluginSpan, th config.Theme) string {
	rows := strings.Split(Clean(text), "\n")
	return strings.Join(PluginInlineRows(text, spans, rows, th, false), "\n")
}

// PluginInlineRows decorates the caller's cleaned, wrapped plain rows.
// Layout may fold or discard whitespace but must precede ellipsis clipping.
func PluginInlineRows(text string, spans []view.PluginSpan, rows []string, th config.Theme, heading bool) []string {
	return pluginStyle{theme: th, heading: heading}.rows(text, spans, rows)
}

type pluginStyle struct {
	theme            config.Theme
	heading, checked bool
}

// Validate the whole projection before applying even the first style. In
// particular, never clean fragments separately: an escape can straddle them.
func validPluginSpans(text string, spans []view.PluginSpan) bool {
	// The largest field that can carry spans is a panel text block.
	if len(spans) == 0 || len(spans) > 64 || len(text) > 8192 {
		return false
	}
	for _, s := range spans {
		if s.Text == "" || !strings.HasPrefix(text, s.Text) || !utf8.ValidString(s.Text) {
			return false
		}
		for _, r := range s.Text {
			if sourceRune(r) != r {
				return false
			}
		}
		switch s.Tone {
		case "", "default", "muted", "dim", "accent", "success", "warning", "danger":
		default:
			return false
		}
		text = text[len(s.Text):]
	}
	return text == ""
}

func (p pluginStyle) paint(text string, s view.PluginSpan) string {
	th := p.theme
	color := th.Text
	switch s.Tone {
	case "muted":
		color = th.Muted
	case "dim":
		color = visualDim(th)
	case "accent":
		color = th.Accent
	case "success":
		color = th.Success
	case "warning":
		color = th.Warning
	case "danger":
		color = th.Error
	default:
		if p.heading || s.Code {
			color = th.Accent
		}
	}
	if p.checked {
		color = visualDim(th)
	}
	st := lipgloss.NewStyle().Bold(p.heading || s.Bold).Italic(s.Italic).Underline(s.Underline).Strikethrough(s.Strike && !p.checked)
	if color != "" {
		st = st.Foreground(lipgloss.Color(color))
	}
	if s.Code {
		st = st.Background(lipgloss.Color(cardColor(th)))
	}
	out := st.Render(text)
	if p.checked {
		out = "\x1b[9m" + out + "\x1b[29m"
	}
	return out
}

func (p pluginStyle) rows(text string, spans []view.PluginSpan, rows []string) []string {
	var span view.PluginSpan
	if validPluginSpans(text, spans) {
		if len(spans) == 1 {
			span = spans[0]
		} else if styled := p.project(text, spans, rows); styled != nil {
			return styled
		}
	}
	for i, row := range rows {
		rows[i] = p.paint(row, span)
	}
	return rows
}

// Walk the original and the layout together. Use the style of the first
// rune of each grapheme, even if a span splits the cluster. If the layout
// changed more than whitespace, discard the entire style projection.
func (p pluginStyle) project(text string, spans []view.PluginSpan, rows []string) []string {
	styled := make([]string, len(rows))
	text = strings.ReplaceAll(text, "\t", " ")
	offset, end, index := 0, len(spans[0].Text), 0
	for i, row := range rows {
		var out strings.Builder
		start := 0
		g := uniseg.NewGraphemes(row)
		for g.Next() {
			skip, size := pluginCluster(text[offset:], g.Str())
			if size == 0 {
				return nil
			}
			offset += skip
			from, _ := g.Positions()
			for offset >= end && index+1 < len(spans) {
				if start < from {
					out.WriteString(p.paint(row[start:from], spans[index]))
				}
				start = from
				index++
				end += len(spans[index].Text)
			}
			offset += size
		}
		if start < len(row) {
			out.WriteString(p.paint(row[start:], spans[index]))
		}
		styled[i] = out.String()
	}
	return styled
}

// Word wrapping may drop spaces and newlines. Clean expands a tab to a
// space and oneLine can fold a run of Unicode whitespace into one space.
func pluginCluster(text, cluster string) (skip, size int) {
	for i, r := range text {
		if strings.HasPrefix(text[i:], cluster) {
			return i, len(cluster)
		}
		if !unicode.IsSpace(r) {
			break
		}
		if cluster == " " && r != '\n' {
			return i, utf8.RuneLen(r)
		}
	}
	return 0, 0
}
