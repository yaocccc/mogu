package render

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func (d Dashboard) activityWidget(w int, t config.Theme) widgetBody {
	cols := heatmapWeeks(w)
	if d.Activity == nil && !d.ActivityLoading {
		return d.missing(w, t)
	}
	window := ActivityWindow{TodayIndex: view.ActivityWeeks*7 - 1}
	if d.Activity != nil {
		window = *d.Activity
	}
	palette := activityPalette(t)
	rows, a := activityRows(window, 0, 0, cols, t, d.ActivityLoading, palette)
	if s := d.stats(); s != nil {
		if total := totalsForWeeks(s, cols); total != nil {
			rows = append(rows, widgetLines(countLabel(total.Sessions, "session", "个会话", t)+" · "+countLabel(total.Projects, "active project", "个活跃项目", t), w, t.Muted)...)
		}
	} else if a.loading {
		rows = append(rows, widgetLines(tr(t, "Loading history…", "正在加载历史…"), w, t.Muted)...)
	}
	return widgetBody{rows: rows, activity: a}
}

// Metric rows align at ordinary widths and fall back to wrapping rather than clipping digits.
func metricRow(label, value string, labelWidth, w int) []string {
	n := ansi.StringWidth(label)
	gap := max(1, labelWidth-n+2)
	if n+gap+ansi.StringWidth(value) <= w {
		return []string{label + strings.Repeat(" ", gap) + value}
	}
	return wrapWidget(label+" "+value, w)
}

func measured(value string, nonzero bool, color string, t config.Theme) string {
	if !nonzero {
		color = t.Muted
	}
	return paint(value, color)
}

func (d Dashboard) todayWidget(w int, t config.Theme) widgetBody {
	s := d.stats()
	if s == nil {
		return d.missing(w, t)
	}
	var rows []string
	for _, m := range []struct {
		label string
		n     int
	}{{tr(t, "Sessions", "会话"), s.TodaySessions}, {tr(t, "Turns", "轮次"), s.TodayTurns}, {tr(t, "Active projects", "活跃项目"), s.TodayProjects}, {tr(t, "Tool calls", "工具调用"), s.TodayTools}} {
		value := dashboardNumber(int64(m.n))
		rows = append(rows, metricRow(paint(m.label, t.Muted), measured(value, m.n != 0, t.Text, t), w-len(value)-2, w)...)
	}
	return widgetBody{rows: rows}
}

func (d Dashboard) worktreeWidget(w int, t config.Theme) widgetBody {
	g := d.Git
	if g == nil {
		s := tr(t, "Checking Git…", "正在检查 Git…")
		if d.GitReady {
			s = tr(t, "Not a worktree or Git unavailable", "不是 Git 工作区或 Git 不可用")
		}
		return widgetBody{rows: widgetLines(s, w, t.Muted)}
	}
	state, color := countLabel(g.ChangedFiles, "changed file", "个文件有改动", t), t.Muted
	switch {
	case g.Truncated:
		state, color = dashboardNumber(int64(g.ChangedFiles))+tr(t, "+ changed files · partial", "+ 个文件有改动 · 不完整"), t.Warning
	case g.Conflicts > 0:
		state, color = state+tr(t, " · conflicts", " · 有冲突"), t.Error
	case g.ChangedFiles == 0:
		state, color = tr(t, "clean", "无改动"), t.Success
	}
	status := paint(oneLine(g.Branch), t.Text) + paint(" · ", t.Muted) + paint(state, color)
	if d.GitCached {
		status += paint(tr(t, " · cached", " · 缓存"), t.Muted)
	}
	rows := wrapWidget(status, w)
	if g.LinesKnown {
		diff := measured("+"+dashboardNumber(int64(g.AddedLines)), g.AddedLines != 0, t.Success, t) + "  " +
			measured("−"+dashboardNumber(int64(g.DeletedLines)), g.DeletedLines != 0, t.Error, t)
		rows = append(rows, wrapWidget(diff, w)...)
	} else {
		rows = append(rows, widgetLines(tr(t, "Tracked lines unavailable", "已跟踪文件的行数不可用"), w, t.Muted)...)
	}
	return widgetBody{rows: rows}
}

func (d Dashboard) modelWidget(w int, t config.Theme) widgetBody {
	s := d.stats()
	if s == nil {
		return d.missing(w, t)
	}
	// The wire omits an empty list, so nil and empty both mean no activity
	// (pi-goui's nil marked legacy caches, which Mogu never reads).
	if len(s.Models) == 0 {
		return widgetBody{rows: widgetLines(tr(t, "No model activity", "暂无模型活动"), w, t.Muted)}
	}
	// History is ranked by response count. Reserve one of the four rows for
	// Other only if there are more models than fit.
	named := s.Models
	if len(named) > 4 {
		named = named[:3]
	}
	// Use a quiet accent-to-gray ramp; reserve status colors for actual status.
	ar, ag, ab, _ := lipgloss.Color(t.Accent).RGBA()
	mr, mg, mb, _ := lipgloss.Color(t.Muted).RGBA()
	var colors [4]string
	for i, parts := range [...]uint32{3, 2, 1, 0} {
		tint := func(a, m uint32) uint32 { return (parts*a + (4-parts)*m) / 4 >> 8 }
		colors[i] = fmt.Sprintf("#%02x%02x%02x", tint(ar, mr), tint(ag, mg), tint(ab, mb))
	}
	// Assign colors by name, independently of display rank, so a change in
	// shares doesn't recolor an unchanged set of models.
	named = slices.Clone(named)
	slices.SortFunc(named, func(a, b view.ActivityCount) int { return strings.Compare(a.Name, b.Name) })
	type segment struct {
		view.ActivityCount
		color string
	}
	models := make([]segment, 0, 4)
	total := 0
	for i, c := range named {
		models = append(models, segment{c, colors[i]})
		total += c.Count
	}
	if len(named) < len(s.Models) {
		other := 0
		for _, c := range s.Models[len(named):] {
			other += c.Count
		}
		models = append(models, segment{view.ActivityCount{Name: tr(t, "Other", "其他"), Count: other}, t.Muted})
		total += other
	}
	if total == 0 {
		return widgetBody{rows: widgetLines(tr(t, "No model activity", "暂无模型活动"), w, t.Muted)}
	}
	slices.SortStableFunc(models, func(a, b segment) int { return cmp.Compare(b.Count, a.Count) })
	var rows []string
	cells := w - len(models) + 1 // one blank cell between segments
	if cells >= len(models) {
		var bar strings.Builder
		used, running := 0, 0
		for i, model := range models {
			running += model.Count
			end := max(used+1, min(cells-(len(models)-i-1), int(math.Round(float64(running)/float64(total)*float64(cells)))))
			if i > 0 {
				bar.WriteByte(' ')
			}
			bar.WriteString(paint(strings.Repeat("━", end-used), model.color))
			used = end
		}
		rows = append(rows, bar.String())
	}
	for _, model := range models {
		pct := fmt.Sprintf("%.0f%%", float64(model.Count)*100/float64(total))
		if pct == "0%" && model.Count > 0 {
			pct = "<1%"
		}
		nameWidth := w - ansi.StringWidth(pct) - 4 // marker, space and a two-cell value gutter
		nameColor := t.Text
		if model.color == t.Muted {
			nameColor = t.Muted
		}
		marker := paint("■", model.color)
		if nameWidth < 1 {
			rows = append(rows, widgetLines("■ "+oneLine(model.Name)+" "+pct, w, nameColor)...)
			continue
		}
		label := widgetLines(model.Name, nameWidth, nameColor)
		if len(label) == 0 {
			label = []string{"—"}
		}
		rows = append(rows, metricRow(marker+" "+label[0], paint(pct, t.Text), w-ansi.StringWidth(pct)-2, w)...)
		for _, part := range label[1:] {
			rows = append(rows, "  "+part)
		}
	}
	return widgetBody{rows: rows}
}

func (d Dashboard) shortcutsWidget(w int, t config.Theme) widgetBody {
	var rows []string
	keyWidth := 9 // Shift+Tab; all four default descriptions start on the same cell.
	for _, shortcut := range d.Shortcuts {
		keyWidth = max(keyWidth, ansi.StringWidth(oneLine(shortcut.Key)))
	}
	for _, shortcut := range d.Shortcuts {
		rows = append(rows, metricRow(paint(oneLine(shortcut.Key), t.Accent), paint(oneLine(shortcut.Label), t.Muted), keyWidth, w)...)
	}
	return widgetBody{rows: rows}
}

// quotaWidget is the plan-usage body shared with the sidebar detail.
func (d Dashboard) quotaWidget(w int, t config.Theme) widgetBody {
	return widgetBody{rows: planUsageRows(d.Quotas, w, t)}
}
