package render

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

// The dashboard is ported from pi-goui internal/core/render/dashboard*.go and
// activity_heatmap.go. The history window and statistics are the daemon's
// (view.Dashboard, daemon-local calendar); rendering never reads the clock,
// files or network. Plugin meters share their rows with the sidebar detail.

// ActivityWindow is the daemon's heatmap window on its own calendar. Start is
// the date of the oldest Monday at UTC midnight, used only for calendar
// arithmetic and formatting, never converted to the client's time zone.
type ActivityWindow struct {
	Start      time.Time
	TodayIndex int // later cells in the current week remain blank
	Counts     [view.ActivityDays]int
	Stats      *view.DashboardStats // nil if no current statistics are available
}

// Dashboard contains presentation snapshots only. The caller owns refresh and scrolling.
type Dashboard struct {
	Welcome         *string // nil uses the default; an empty message hides the heading
	Layout          config.DashboardLayout
	Date            time.Time // the heading date; zero hides it
	PluginCards     []view.PluginCard
	PluginState     *DisplayState
	Activity        *ActivityWindow
	ActivityLoading bool // heatmap skeleton only
	StatsLoading    bool
	Disconnected    bool // no daemon connection: history cannot load now
	Git             *view.GitStatus
	GitReady        bool
	GitCached       bool
	Shortcuts       []DashboardShortcut
	PluginMeters    []view.PluginMeterCard
	MeterTime       time.Time // daemon minute for quota countdowns
	PluginTime      time.Time // daemon second for live rows
}

type DashboardShortcut struct{ Key, Label string }

// DashboardDoc is the laid-out dashboard: plain rows plus the heatmap's hit
// geometry for hover and the loading pulse.
type DashboardDoc struct {
	Rows     []string
	LiveRows []int
	Buttons  []PluginButton
	Meters   []DashboardMeter
	activity *dashboardActivity
}

// DashboardMeter is a whole interactive meter group in document cells.
type DashboardMeter struct {
	Card                view.PluginMeterCard
	X, Y, Width, Height int
}

func (d DashboardDoc) LineCount() int { return len(d.Rows) }

func (d DashboardDoc) Line(i int) string {
	return at(d.Rows, i)
}

func (d DashboardDoc) Text() string { return strings.Join(d.Rows, "\n") }

// NewActivityWindow is an empty window ending on day's calendar date (in
// day's own location): Start is the Monday of the oldest week at UTC
// midnight, like pi-goui session.NewActivityWindow.
func NewActivityWindow(day time.Time) ActivityWindow {
	today := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
	todayIndex := (view.ActivityWeeks-1)*7 + (int(today.Weekday())+6)%7
	return ActivityWindow{Start: today.AddDate(0, 0, -todayIndex), TodayIndex: todayIndex}
}

// WireActivityWindow converts the daemon's window; ok is false for a
// malformed one (bad date, index out of range), which is then not shown.
func WireActivityWindow(w *view.ActivityWindow) (ActivityWindow, bool) {
	if w == nil {
		return ActivityWindow{}, false
	}
	start, err := time.Parse(time.DateOnly, w.Start)
	if err != nil || w.TodayIndex < 0 || w.TodayIndex >= view.ActivityDays {
		return ActivityWindow{}, false
	}
	return ActivityWindow{Start: start, TodayIndex: w.TodayIndex, Counts: w.Counts, Stats: w.Stats}, true
}

// Today is the daemon's calendar date of the window's last day.
func (w ActivityWindow) Today() time.Time { return w.Start.AddDate(0, 0, w.TodayIndex) }

// Loading reports whether the heatmap shows its pulsing skeleton.
func (d DashboardDoc) Loading() bool { return d.activity != nil && d.activity.loading }

type widgetBody struct {
	rows     []string
	liveRows []int
	buttons  []PluginButton
	meter    *view.PluginMeterCard
	activity *dashboardActivity // optional hit geometry relative to this widget's body
}

// title and scope are English; titleZh and scopeZh are their Chinese copy.
type dashboardWidget struct {
	id, title, titleZh, scope, scopeZh string
	body                               func(Dashboard, int, config.Theme) widgetBody
}

var dashboardWidgets = [...]dashboardWidget{
	{"activity", "■ ACTIVITY", "■ 活动", "", "", Dashboard.activityWidget},
	{"today", "◷ TODAY", "◷ 今日", "", "", Dashboard.todayWidget},
	{"worktree", "⑂ WORKTREE", "⑂ 工作区", "", "", Dashboard.worktreeWidget},
	{"model-usage", "◆ MODEL USAGE", "◆ 模型使用", "7 days · responses", "近 7 天 · 回复", Dashboard.modelWidget},
	{"token-usage", "◈ TOKEN USAGE", "◈ Token 用量", "7 days", "近 7 天", Dashboard.tokenWidget},
	{"project-activity", "▥ PROJECT ACTIVITY", "▥ 项目活动", "7 days · turns", "近 7 天 · 轮次", Dashboard.projectWidget},
	{"weekly-activity", "▦ WEEKLY ACTIVITY", "▦ 每周活动", "7 days · turns", "近 7 天 · 轮次", Dashboard.weeklyWidget},
	{"keyboard-shortcuts", "› SHORTCUTS", "› 快捷键", "", "", Dashboard.shortcutsWidget},
}

// HistoryWidgets are the widgets fed by the daemon's history scan.
var HistoryWidgets = [...]string{"activity", "today", "model-usage", "token-usage", "project-activity", "weekly-activity"}

const DefaultDashboardWelcome = "A quiet place to work."

// DefaultDashboardWelcomeZh is DefaultDashboardWelcome in Chinese.
const DefaultDashboardWelcomeZh = "安静的工作空间。"

// DashboardWelcomeText keeps explicit line breaks (including empty lines),
// never terminal controls. nil uses the default welcome in the optional
// language; a saved message is the user's own text and is never translated.
func DashboardWelcomeText(value *string, langs ...i18n.Language) string {
	if value == nil {
		return at(langs, 0).Text(DefaultDashboardWelcome, DefaultDashboardWelcomeZh)
	}
	s := Clean(strings.ReplaceAll(strings.ReplaceAll(*value, "\r\n", "\n"), "\r", "\n"))
	if strings.TrimSpace(s) == "" {
		return ""
	}
	return s
}

func (d Dashboard) Document(width, height int, theme config.Theme) DashboardDoc {
	width = max(1, width)
	const minCol, gutter = 28, 6
	// Keep the workbench off the edges. Shrink the inset before sacrificing
	// content on tiny terminals; cap the spread on very wide monitors.
	inset := max(min(4, width/20), (width-98)/2)
	width -= 2 * inset
	cols := min(2, max(1, (width+gutter)/(minCol+gutter)))
	// Both kinds of plugin widgets participate in the same layout as
	// built-ins. A missing or empty meter never reserves a grid cell.
	byID := make(map[string]dashboardWidget, len(dashboardWidgets)+len(d.PluginCards)+len(d.PluginMeters))
	for _, w := range dashboardWidgets {
		byID[w.id] = w
	}
	var ids []string
	for _, card := range d.PluginMeters {
		title, zh := oneLine(card.Title), oneLine(card.TitleZh)
		meters := PluginMeters(card.Meters, d.MeterTime)
		if title == "" || len(meters) == 0 {
			continue
		}
		if zh == "" {
			zh = title
		}
		id := config.MeterPrefix + card.ID
		ids = append(ids, id)
		byID[id] = dashboardWidget{
			title: "󰑐 " + title, titleZh: "󰑐 " + zh,
			body: func(_ Dashboard, w int, t config.Theme) widgetBody {
				draw := meterRows
				if card.Variant == "compact" {
					draw = compactMeterRows
				}
				return widgetBody{rows: draw(meters, w, t), meter: &card}
			},
		}
	}
	for _, card := range d.PluginCards {
		id := config.CardPrefix + card.ID
		ids = append(ids, id)
		byID[id] = pluginWidget(card, d.PluginState)
	}
	var widgets []dashboardWidget
	for _, pref := range d.Layout.WithPlugins(ids) {
		if w, ok := byID[pref.ID]; ok && !pref.Hidden {
			widgets = append(widgets, w)
		}
	}
	var rows []string
	margin := strings.Repeat(" ", inset)
	center := func(s, color string) {
		for line := range strings.SplitSeq(ansi.Wrap(s, width, ""), "\n") {
			line = fit(line, width)
			rows = append(rows, margin+strings.Repeat(" ", (width-ansi.StringWidth(line))/2)+paint(line, color))
		}
	}
	if welcome := DashboardWelcomeText(d.Welcome, theme.Language); welcome != "" {
		center(welcome, theme.Text)
	}
	if !d.Date.IsZero() {
		center(dashboardDate(d.Date, theme), theme.Muted)
	}
	if len(rows) > 0 && len(widgets) > 0 {
		rows = append(rows, "")
		if height >= 24 {
			rows = append(rows, "")
		}
	}
	// Column widths belong to the grid, not the row. An odd last widget
	// leaves its neighbor empty; only a lone widget moves to the center.
	available := width - gutter*(cols-1)
	gridLeft := inset
	if len(widgets) == 1 {
		firstColWidth := (available + cols - 1) / cols
		gridLeft += (width - firstColWidth) / 2
	}
	gridMargin := strings.Repeat(" ", gridLeft)
	var activity *dashboardActivity
	var buttons []PluginButton
	var liveRows []int
	var targets []DashboardMeter
	for first := 0; first < len(widgets); first += cols {
		bandCols := min(cols, len(widgets)-first)
		if first > 0 {
			rows = append(rows, "")
			if height >= 28 {
				rows = append(rows, "")
			}
		}
		var band [][]string
		var widths []int
		headerHeight, tallest := 0, 0
		for col := 0; col < bandCols; col++ {
			w := available / cols
			if col < available%cols {
				w++
			}
			widget := widgets[first+col]
			title := widget.header(w, theme)
			band = append(band, title)
			widths = append(widths, w)
			headerHeight = max(headerHeight, len(title))
		}
		if height >= 28 {
			headerHeight++
		}
		left := gridLeft
		for col, title := range band {
			w := widths[col]
			body := widgets[first+col].body(d, w, theme)
			if c := body.meter; c != nil && (c.Popover == "hover" || c.Popover == "click") {
				targets = append(targets, DashboardMeter{*c, left, len(rows), w, headerHeight + len(body.rows)})
			}
			for _, y := range body.liveRows {
				liveRows = append(liveRows, len(rows)+headerHeight+y)
			}
			for _, btn := range body.buttons {
				btn.X += left
				btn.Y += len(rows) + headerHeight
				buttons = append(buttons, btn)
			}
			if a := body.activity; a != nil {
				offset := len(rows) + headerHeight
				a.left += left
				a.gridRow += offset
				activity = a
			}
			title = append(title, make([]string, headerHeight-len(title))...)
			band[col] = append(title, body.rows...)
			tallest = max(tallest, len(band[col]))
			left += w + gutter
		}
		for y := 0; y < tallest; y++ {
			var line strings.Builder
			line.WriteString(gridMargin)
			for i, block := range band {
				s := at(block, y)
				line.WriteString(s)
				if i+1 < len(band) {
					line.WriteString(strings.Repeat(" ", widths[i]-ansi.StringWidth(s)+gutter))
				}
			}
			rows = append(rows, strings.TrimRight(line.String(), " "))
		}
	}
	// Base the insets on the actual wrapped content. Center a short
	// workbench in the transcript viewport, without adding a scroll step.
	pad := min(2, max(0, height)/12)
	if spare := height - len(rows); spare >= 0 {
		pad = spare / 2
	}
	if pad > 0 {
		padded := make([]string, len(rows)+2*pad)
		copy(padded[pad:], rows)
		rows = padded
		for i := range liveRows {
			liveRows[i] += pad
		}
		for i := range targets {
			targets[i].Y += pad
		}
		for i := range buttons {
			buttons[i].Y += pad
		}
		if activity != nil {
			activity.gridRow += pad
		}
	}
	return DashboardDoc{Rows: rows, LiveRows: liveRows, Buttons: buttons, Meters: targets, activity: activity}
}

func (widget dashboardWidget) header(w int, t config.Theme) []string {
	widget.title, widget.scope = tr(t, widget.title, widget.titleZh), tr(t, widget.scope, widget.scopeZh)
	if widget.id == "activity" {
		widget.scope = countLabel(heatmapWeeks(w), "week", "周", t)
	}
	title := widgetLines(widget.title, w, t.Text)
	for i := range title {
		title[i] = "\x1b[1m" + title[i] + "\x1b[22m"
	}
	if widget.scope != "" {
		meta := paint(widget.scope, t.Muted)
		if gap := w - ansi.StringWidth(title[0]) - ansi.StringWidth(meta); len(title) == 1 && gap >= 2 {
			title[0] += strings.Repeat(" ", gap) + meta
		} else {
			for _, line := range widgetLines(widget.scope, w, t.Muted) {
				title = append(title, strings.Repeat(" ", w-ansi.StringWidth(line))+line)
			}
		}
	}
	return title
}

// Keep styled spans (keys, diff counts, etc.) intact when a column narrows.
// Callers clean external labels before applying styles.
func wrapWidget(styled string, width int) []string {
	if ansi.StringWidth(styled) <= width {
		return []string{styled}
	}
	// A wrapped ANSI span cannot run into the next widget in the same band.
	return widgetLines(ansi.Strip(styled), width, "")
}

func (d Dashboard) missing(w int, t config.Theme) widgetBody {
	s := tr(t, "History unavailable", "历史不可用")
	switch {
	case d.ActivityLoading || d.StatsLoading:
		s = tr(t, "Loading history…", "正在加载历史…")
	case d.Disconnected:
		s = tr(t, "Daemon disconnected", "与 daemon 断开")
	}
	return widgetBody{rows: widgetLines(s, w, t.Muted)}
}

func (d Dashboard) stats() *view.DashboardStats {
	if d.Activity == nil {
		return nil
	}
	return d.Activity.Stats
}

// dashboardWeeks is the width of the legacy ActivityTotals (pi-goui
// session.DashboardWeeks).
const dashboardWeeks = 16

// totalsForWeeks is pi-goui's DashboardStats.TotalsForWeeks.
func totalsForWeeks(s *view.DashboardStats, weeks int) *view.ActivityTotals {
	if weeks > 0 && weeks <= len(s.ByWeeks) {
		return &s.ByWeeks[weeks-1]
	}
	if weeks == dashboardWeeks {
		return s.ActivityTotals
	}
	return nil
}

// Token field bits of view.DashboardStats.TokenKnown.
const (
	tokenInput uint8 = 1 << iota
	tokenOutput
	tokenCacheRead
	tokenCacheWrite
)

// Columns show the newest weeks that fit, oldest on the left.
const weekDays = 7

type dashboardActivity struct {
	window                        ActivityWindow
	columns, gridRow, left, width int
	stride                        int // uniform distance between adjacent weeks
	loading                       bool
	loadingTile, dimTile          string
	skeleton, pulse               [weekDays]string
}

func heatmapWeeks(width int) int { return min(view.ActivityWeeks, (width+1)/2) }

func activityRows(window ActivityWindow, top, left, columns int, theme config.Theme, loading bool, palette [activityShades]string) ([]string, *dashboardActivity) {
	window.TodayIndex = min(window.TodayIndex, len(window.Counts)-1)
	days := max(0, window.TodayIndex+1)
	const stride = 2 // One gutter between weeks; use extra room for older weeks.
	a := &dashboardActivity{window: window, columns: columns, stride: stride, gridRow: top, left: left, width: stride*(columns-1) + 1, loading: loading, loadingTile: paint(activityGlyph, theme.Muted), dimTile: paint(activityGlyph, theme.Dim)}
	var active []int
	for _, count := range window.Counts[min(days, (view.ActivityWeeks-columns)*7):days] {
		if count > 0 {
			active = append(active, count)
		}
	}
	slices.Sort(active)
	levels := slices.Compact(active)
	var rows []string
	for weekday := 0; weekday < weekDays; weekday++ {
		var line strings.Builder
		for col := 0; col < columns; col++ {
			day := a.dayIndex(col, weekday)
			tile := " "
			if day >= 0 && day < days {
				tile = a.loadingTile
				if !loading {
					tile = palette[activityLevel(window.Counts[day], levels)]
				}
			}
			if col > 0 {
				line.WriteString(strings.Repeat(" ", a.stride-1))
			}
			line.WriteString(tile)
		}
		s := line.String()
		rows = append(rows, s)
		if loading {
			a.skeleton[weekday] = strings.TrimRight(s, " ")
			a.pulse[weekday] = strings.ReplaceAll(a.skeleton[weekday], a.loadingTile, a.dimTile)
		}
	}
	return rows, a
}

// Inset squares leave vertical gutters even on terminals with no line spacing.
const activityGlyph = "■"
const activityShades = 5

func activityPalette(theme config.Theme) [activityShades]string {
	br, bg, bb, _ := lipgloss.Color(theme.Background).RGBA()
	ar, ag, ab, _ := lipgloss.Color(theme.Accent).RGBA()
	var tiles [activityShades]string
	for i, weight := range [...]uint32{16, 37, 58, 79, 100} {
		mix := func(base, accent uint32) uint32 {
			return ((100-weight)*base + weight*accent) / 100 >> 8
		}
		color := fmt.Sprintf("#%02x%02x%02x", mix(br, ar), mix(bg, ag), mix(bb, ab))
		tiles[i] = paint(activityGlyph, color)
	}
	return tiles
}

// Rank distinct nonzero counts within this window. Busy months don't turn
// into a single colour, and an outlier can't wash out all the ordinary days.
func activityLevel(count int, levels []int) int {
	if count == 0 {
		return 0
	}
	if len(levels) == 1 {
		return 2
	}
	i, _ := slices.BinarySearch(levels, count)
	return 1 + (i*(activityShades-2)+(len(levels)-1)/2)/(len(levels)-1)
}

// Pulse pulses the whole skeleton together using the UI tick, without
// changing layout or rebuilding the document. The rest of the dashboard
// stays steady. visible are the rows from offset on, modified in place.
func (d DashboardDoc) Pulse(visible []string, offset, frame int) {
	a := d.activity
	if a == nil || !a.loading || frame/8%2 == 0 {
		return
	}
	for row := max(offset, a.gridRow); row < min(offset+len(visible), a.gridRow+weekDays); row++ {
		i := row - offset
		y := row - a.gridRow
		if a.skeleton[y] != "" {
			visible[i] = strings.Replace(visible[i], a.skeleton[y], a.pulse[y], 1)
		}
	}
}

func (a *dashboardActivity) dayIndex(week, weekday int) int {
	return (view.ActivityWeeks-a.columns+week)*weekDays + weekday
}

// ActivityCell is one hovered heatmap day on the daemon's calendar.
type ActivityCell struct {
	Date  time.Time
	Count int
}

// ActivityAt resolves only a rendered data cell, never a gutter or a loading
// placeholder. row is absolute in the document; cell is the column.
func (d DashboardDoc) ActivityAt(row, cell int) (ActivityCell, bool) {
	a := d.activity
	if a == nil || a.loading {
		return ActivityCell{}, false
	}
	y, x := row-a.gridRow, cell-a.left
	if y < 0 || y >= weekDays || x < 0 || x >= a.width {
		return ActivityCell{}, false
	}
	if x%a.stride != 0 {
		return ActivityCell{}, false
	}
	day := a.dayIndex(x/a.stride, y)
	if day < 0 || day > a.window.TodayIndex {
		return ActivityCell{}, false
	}
	return ActivityCell{Date: a.window.Start.AddDate(0, 0, day), Count: a.window.Counts[day]}, true
}
