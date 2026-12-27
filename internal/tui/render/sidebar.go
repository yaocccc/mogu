package render

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
	"github.com/yaocccc/mogu/internal/view"
)

// SessionRow is one line of the model's flattened, scrollable list.
type SessionRow struct {
	Kind                             string // "" (session), "heading", "project", "pager", or "notice"
	Name, Short, Status              string
	Host, Project, Checkout, Age     string
	Depth                            int
	Selected, Hovered, Indented      bool
	Expanded, Grouping, Add, Actions bool
	Pager, Hover                     HistoryAction
	Busy                             bool
}

// HistoryPreview is the collapsed session window supplied by the controller.
const HistoryPreview = 5

type SidebarContext struct {
	Usage []PlanQuota // built-in quota meters; see UsageMore for a details-only footer
	// UsageMore marks hover-only detail rows: without meters the footer shows
	// a neutral "…" entry instead of a blank middle.
	UsageMore                            bool
	Connected                            bool
	DaemonName                           string
	DaemonHover, ResumeHover             bool
	NewKey, HomeKey                      string
	InboxLabel                           string
	InboxCount                           int
	InboxHover, InboxSelected            bool
	Draft                                bool
	RowCount, HistoryOffset              int // includes headings, notices and pagers
	Plugins                              []view.PluginCard
	PluginState                          *DisplayState
	PluginTime                           time.Time
	pluginBody                           *widgetBody
	PluginHoverX, PluginHoverY           int // content-relative column and screen row
	PluginScroll                         int
	Frame                                int // Shared working-message animation frame.
	SettingsHover                        bool
	NewHover                             bool
	HomeHover, HomeSelected, NewSelected bool
	FocusRow                             int // Absolute row plus one; zero for none.
}

type SidebarLayout struct {
	navPadding, footerRule                                         bool
	DaemonRow, NewRow, HomeRow, InboxRow, UsageRow                 int // -1 when hidden
	HistoryStart, HistoryCount, HistoryOffset, HistoryTotal        int
	PluginRow, PluginStart, PluginCount, PluginOffset, PluginTotal int
}

func SidebarGeometry(height int, context SidebarContext) SidebarLayout {
	end := max(0, height)
	l := SidebarLayout{DaemonRow: -1, NewRow: -1, HomeRow: -1, InboxRow: -1, UsageRow: -1, PluginRow: -1}
	if end >= 5 {
		end--
		l.UsageRow = end
	}
	// Drop padding before sacrificing the preview on short terminals.
	l.navPadding = end >= 3+2+HistoryPreview
	if end > 0 {
		l.DaemonRow = 0
	}
	if end > 1 {
		l.NewRow = 1 + Variant(l.navPadding, 1, 0)
	}
	if end > 2 {
		l.HomeRow = l.NewRow + 1
	}
	l.HistoryStart = min(end, 3+Variant(l.navPadding, 2, 0))
	// Reuse Home's lower padding so the normal session window keeps its height.
	if context.InboxLabel != "" && l.HomeRow >= 0 && l.HomeRow+1 < end {
		l.InboxRow = l.HomeRow + 1
		l.HistoryStart = max(l.HistoryStart, l.InboxRow+1)
	}
	l.HistoryTotal = max(0, context.RowCount)

	pluginTotal := 0
	if context.pluginBody != nil {
		pluginTotal = len(context.pluginBody.rows)
	} else {
		for _, card := range context.Plugins {
			pluginTotal += 2 + strings.Count(stripCommands(card.Text), "\n")
		}
	}
	// The plugin panel has its own scroll window and a rule on either side.
	l.PluginTotal = pluginTotal
	room := end - l.HistoryStart
	if count := min(6, pluginTotal, room-HistoryPreview-2); count > 0 && count >= min(2, pluginTotal) {
		l.PluginCount = count
		end -= count + 2
		l.PluginRow, l.PluginStart = end, end+1
		l.footerRule = true
	} else if room > HistoryPreview && l.HistoryTotal >= room {
		end--
		l.footerRule = true
	}
	l.PluginOffset = min(max(0, context.PluginScroll), pluginTotal-l.PluginCount)
	l.HistoryCount = min(l.HistoryTotal, end-l.HistoryStart)
	l.HistoryOffset = min(max(0, context.HistoryOffset), l.HistoryTotal-l.HistoryCount)
	return l
}

// Only the outer padding extends the hit areas of the adjacent navigation rows.
func (l SidebarLayout) NewHit(y int) bool {
	if l.NewRow < 0 {
		return false
	}
	return y == l.NewRow || l.navPadding && y == l.NewRow-1
}

func (l SidebarLayout) HomeHit(y int) bool {
	return l.HomeRow >= 0 && (y == l.HomeRow || l.navPadding && l.InboxRow < 0 && y == l.HomeRow+1)
}

func (l SidebarLayout) InboxHit(y int) bool {
	return l.InboxRow >= 0 && y == l.InboxRow
}

// DisplayPath abbreviates paths inside home (the daemon host's home
// directory, which owns every path Mogu shows) for display only.
func DisplayPath(path, home string) string {
	if home != "" && filepath.IsAbs(path) {
		rel, err := filepath.Rel(home, path)
		if err == nil && rel == "." {
			return "~"
		}
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "~/" + filepath.ToSlash(rel)
		}
	}
	return path
}

// SidebarContentBounds reserves a right-side divider and one cell of padding on each side.
func SidebarContentBounds(width int) (start, length int) {
	return min(1, max(0, width-1)), max(0, width-3)
}

// sidebarListScroll appends the scroll gutter for a clipped single-row list.
func (v *sidebarView) sidebarListScroll(line string, width, row, offset, visible, total int) string {
	return line + strings.Repeat(" ", max(0, width-ansi.StringWidth(line))+1) + v.sidebarScrollMark(len(v.rows), row, offset, visible, total)
}

func (v *sidebarView) sidebarScrollMark(y, row, offset, visible, total int) string {
	start, thumb := ScrollThumb(total, visible, offset)
	// Preserve the frame's exact color at this screen row, including gradients.
	mark := v.divider[y]
	if row >= start && row < start+thumb {
		return strings.Replace(mark, "│", "┃", 1)
	}
	return mark
}

// SidebarRowsWithButtons lays out the rows and their hit targets together.
func SidebarRowsWithButtons(sessions []SessionRow, theme config.Theme, width, height int, ctx SidebarContext) ([]string, []PluginButton) {
	if width <= 0 || height <= 0 {
		return nil, nil
	}
	ctx.RowCount = len(sessions)
	start, inner := SidebarContentBounds(width)
	if ctx.pluginBody == nil {
		ctx.LayoutPlugins(inner, height, theme)
	}
	v := sidebarView{ctx: ctx, theme: theme, colors: sessionPalette(theme), layout: SidebarGeometry(height, ctx), inner: inner, width: width, height: height, padding: start, rows: make([]string, 0, height)}
	v.divider = sidebarDividerLines(height, theme)
	v.rows = append(v.rows, v.cell(sidebarDaemonLine(ctx, inner, theme)))
	v.nav(v.layout.NewRow, ctx.NewKey, ctx.NewSelected, ctx.NewHover)
	v.nav(v.layout.HomeRow, ctx.HomeKey, ctx.HomeSelected, ctx.HomeHover)
	badge := ""
	if ctx.InboxCount > 0 {
		badge = strconv.Itoa(ctx.InboxCount)
	}
	v.nav(v.layout.InboxRow, badge, ctx.InboxSelected, ctx.InboxHover)
	v.history(sessions)
	v.plugins()
	return v.finish(), v.buttons
}

type sidebarView struct {
	ctx                           SidebarContext
	theme                         config.Theme
	colors                        sessionColors
	layout                        SidebarLayout
	inner, width, height, padding int
	rows, divider                 []string
	buttons                       []PluginButton
}

func (v *sidebarView) cell(s string) string {
	// Most rows already fit. Measure them once for both clipping and padding.
	n := ansi.StringWidth(s)
	if n > v.inner || v.inner == 0 {
		s = fit(s, v.inner)
		n = ansi.StringWidth(s)
	}
	if len(v.rows)+1 == v.ctx.FocusRow && s != "" {
		s = rowHighlight(s, v.inner, v.theme)
		n = ansi.StringWidth(s)
	}
	return strings.Repeat(" ", v.padding) + s + strings.Repeat(" ", max(0, v.width-1-v.padding-n))
}

func (v *sidebarView) separator() string {
	return v.cell(paint(strings.Repeat("─", v.inner), v.theme.Muted))
}

func (v *sidebarView) nav(y int, key string, selected, hover bool) {
	if y < 0 {
		return
	}
	v.padTo(y)
	width := v.inner
	key = oneLine(key)
	keyWidth := ansi.StringWidth(key)
	if keyWidth+6 > width {
		key, keyWidth = "", 0
	}
	room := width - keyWidth - Variant(key != "", 2, 0)
	var line string
	if y == v.layout.InboxRow {
		label := "▤ " + oneLine(v.ctx.InboxLabel)
		line = fit(workbenchStyle(label, workbenchColor(Variant(selected || hover, v.theme.Accent, v.theme.Text)), selected), room)
		line += strings.Repeat(" ", max(0, room-ansi.StringWidth(line)))
	} else {
		home := y == v.layout.HomeRow
		line = navRow(room, home, selected, hover, v.theme, !home && v.ctx.Draft)
	}
	if key != "" {
		line += " " + workbenchStyle(key, workbenchColor(visualDim(v.theme)), false) + " "
	}
	// Include the existing left padding in the highlight, not the right margin.
	highlight := hover || y+1 == v.ctx.FocusRow
	span := v.padding + width
	line = cardHighlight(strings.Repeat(" ", v.padding)+line, span, selected, highlight, v.theme)
	v.rows = append(v.rows, line+strings.Repeat(" ", max(0, v.width-1-span)))
}

// SidebarSearchStart is the first content-relative cell of the search button.
func SidebarSearchStart(inner int) int {
	return min(max(0, inner), max(1, inner-3))
}

const sidebarSearch = ""

func sidebarDaemonLine(ctx SidebarContext, inner int, t config.Theme) string {
	if inner <= 0 {
		return ""
	}
	end := SidebarSearchStart(inner)
	line := paint("●", Variant(ctx.Connected, t.Success, t.Error))
	if end >= 3 {
		label := " "
		if name := oneLine(ctx.DaemonName); name != "" && end >= 5 {
			// Fit with separators intact: a combining character can join a space.
			label = fit(" "+name, end-3) + " "
		}
		line += paint(label, Variant(ctx.DaemonHover, t.Accent, t.Text))
		line += paint("›", Variant(ctx.DaemonHover, t.Accent, t.Muted))
	}
	line += strings.Repeat(" ", max(0, end-ansi.StringWidth(line)))
	if end < inner {
		line += strings.Repeat(" ", inner-end-1) + paint(sidebarSearch, Variant(ctx.ResumeHover, t.Accent, t.Muted))
	}
	return line
}

func (v *sidebarView) padTo(row int) {
	for len(v.rows) < row {
		v.rows = append(v.rows, v.cell(""))
	}
}

// The plugin panel reserves its own scroll gutter.
func (v *sidebarView) listWidth(total, visible int) (int, bool) {
	scroll := total > visible && v.inner >= 2
	return Variant(scroll, v.inner-2, v.inner), scroll
}

func (v *sidebarView) history(rows []SessionRow) {
	l := v.layout
	v.padTo(l.HistoryStart)
	rows = rows[l.HistoryOffset : l.HistoryOffset+l.HistoryCount]
	shortCol := 0
	for _, row := range rows {
		shortCol = max(shortCol, min(3, ansi.StringWidth(oneLine(row.Short))))
	}
	for _, row := range rows {
		var line string
		switch row.Kind {
		case "heading", "project":
			line = v.heading(row)
		case "pager":
			line = v.historyActions(row)
		case "notice":
			line = paint(fit(oneLine(row.Name), v.inner), v.theme.Muted)
		default:
			line = v.colors.sessionRow(row, v.inner, shortCol, v.ctx.Frame)
		}
		if row.Selected || row.Hovered {
			line = rowHighlight(line, v.inner, v.theme)
		}
		v.rows = append(v.rows, v.cell(line))
	}
}

// LayoutPlugins measures the same compact document used for drawing and
// scrolling. Only reflow if we actually need the two-cell scroll gutter.
func (c *SidebarContext) LayoutPlugins(inner, height int, th config.Theme) {
	if len(c.Plugins) == 0 {
		return
	}
	c.pluginBody = c.pluginRows(inner, th)
	l := SidebarGeometry(height, *c)
	if l.PluginTotal > l.PluginCount && l.PluginCount > 0 && inner >= 2 {
		c.pluginBody = c.pluginRows(inner-2, th)
	}
}

func (c SidebarContext) pluginRows(width int, th config.Theme) *widgetBody {
	out := &widgetBody{}
	for _, card := range c.Plugins {
		_, _, list := checklistProgress(card.Blocks)
		list = list && c.PluginState != nil
		inset := Variant(list && width > 5, 1, 0)
		body := pluginWidgetBody(card, c.PluginState, width-inset, th, true, c.PluginTime)
		if len(body.rows) == 0 {
			continue
		}
		if len(c.Plugins) != 1 || !list {
			out.rows = append(out.rows, paint(fit(oneLine(card.Title), width), th.Accent))
		}
		for _, y := range body.liveRows {
			out.liveRows = append(out.liveRows, len(out.rows)+y)
		}
		for _, btn := range body.buttons {
			if btn.X == 0 && btn.Width == width-inset {
				btn.Width += inset
			} else {
				btn.X += inset
			}
			btn.Y += len(out.rows)
			out.buttons = append(out.buttons, btn)
		}
		for _, line := range body.rows {
			out.rows = append(out.rows, strings.Repeat(" ", inset)+line)
		}
	}
	return out
}

func (c SidebarContext) PluginTimerVisible(offset, count int) bool {
	return c.pluginBody != nil && TimerVisible(c.pluginBody.liveRows, offset, count)
}

func (v *sidebarView) plugins() {
	l := v.layout
	if l.PluginCount == 0 {
		return
	}
	v.padTo(l.PluginRow)
	v.rows = append(v.rows, v.separator())
	width, scroll := v.listWidth(l.PluginTotal, l.PluginCount)
	body := v.ctx.pluginBody
	buttons := body.buttons
	for row := range l.PluginCount {
		i := row + l.PluginOffset
		line := body.rows[i]
		for len(buttons) > 0 && buttons[0].Y <= i {
			btn := buttons[0]
			buttons = buttons[1:]
			if btn.Y != i {
				continue
			}
			btn.Y = l.PluginStart + row
			hover := btn.Contains(v.ctx.PluginHoverX, v.ctx.PluginHoverY)
			if hover && btn.Width == width {
				line = btn.HoverRow(line, v.ctx.PluginHoverX, v.theme)
			}
			v.buttons = btn.AppendTargets(v.buttons, hover)
		}
		if scroll {
			line = v.sidebarListScroll(line, width, row, l.PluginOffset, l.PluginCount, l.PluginTotal)
		}
		v.rows = append(v.rows, v.cell(line))
	}
}

func (v *sidebarView) finish() []string {
	l := v.layout
	if l.UsageRow >= 0 {
		if l.footerRule {
			v.padTo(l.UsageRow - 1)
			v.rows = append(v.rows, v.separator())
		}
		v.padTo(l.UsageRow)
		v.rows = append(v.rows, v.cell(sidebarFooterLine(v.ctx, v.inner, v.theme)))
	}
	v.padTo(v.height)
	// Put the scrollbar in the divider column on the sidebar's right edge.
	if l.HistoryTotal > l.HistoryCount && v.inner > 0 {
		for row := range l.HistoryCount {
			y := l.HistoryStart + row
			v.divider[y] = v.sidebarScrollMark(y, row, l.HistoryOffset, l.HistoryCount, l.HistoryTotal)
		}
	}
	for i, line := range v.divider {
		v.rows[i] += line
	}
	return v.rows
}

// LeftDivider prepends a single-column vertical boundary to a right-side pane.
func LeftDivider(rows []string, theme config.Theme) {
	for i, line := range sidebarDividerLines(len(rows), theme) {
		rows[i] = line + rows[i]
	}
}

func sidebarDividerLines(height int, theme config.Theme) []string {
	divider := make([]string, height)
	mark := paint("│", theme.Border)
	for i := range divider {
		divider[i] = mark
	}
	return frames.Gradient("sidebar", divider, 1, theme)
}

// SidebarHoverText shares the session hover palette with sidebar-style popups.
func SidebarHoverText(text string, theme config.Theme) string {
	return workbenchStyle(ansi.Strip(text), workbenchAccent(theme), false)
}

// SidebarDetailFrame uses the same text palette and frame gradient as the sidebar.
func SidebarDetailFrame(nameRows, detailRows []string, width int, theme config.Theme) []string {
	body := slices.Concat(nameRows, []string{""}, detailRows)
	return sidebarBox(body, width, theme, true, func(i int, line string) string {
		return workbenchStyle(line, workbenchColor(Variant(i < len(nameRows), theme.Text, theme.Muted)), false)
	})
}

// Inspector, quota and detail boxes share the sidebar gradient. Only the
// inspector can shrink below four columns, dropping padding before borders.
func sidebarBox(body []string, width int, theme config.Theme, rounded bool, style func(int, string) string) []string {
	return frames.Panel{Kind: "sidebar", Width: width, Height: len(body) + 2, Rounded: rounded, Ellipsis: "…", Style: style}.Rows(body, theme)
}

// FooterRange is a half-open cell range [Start, End) relative to the first
// sidebar content cell (SidebarContentBounds). An empty range has End <= Start.
type FooterRange struct{ Start, End int }

func (r FooterRange) Empty() bool { return r.End <= r.Start }

// Contains reports whether content cell x lies in the range.
func (r FooterRange) Contains(x int) bool { return x >= r.Start && x < r.End }

type SidebarFooterCells struct {
	Settings, Usage FooterRange
}

const (
	footerGear = "󰒓"
	footerMore = "…"
)

// SidebarFooterCellsFor reserves the same settings target in both languages.
// Drop the label before dropping quota meters.
func SidebarFooterCellsFor(inner int, ctx SidebarContext) SidebarFooterCells {
	var c SidebarFooterCells
	if inner <= 0 {
		return c
	}
	usage := planUsageMinWidth(ctx.Usage)
	if usage == 0 && ctx.UsageMore {
		usage = 1
	}
	const labelWidth = 10 // gear, space, "Settings"
	c.Settings.End = 1
	if inner >= labelWidth+usage+Variant(usage > 0, 1, 0) {
		c.Settings.End = labelWidth
	}
	if usage > 0 && inner > c.Settings.End+1 {
		c.Usage = FooterRange{c.Settings.End + 1, inner}
	}
	return c
}

func sidebarFooterLine(ctx SidebarContext, inner int, t config.Theme) string {
	c := SidebarFooterCellsFor(inner, ctx)
	if c.Settings.Empty() {
		return ""
	}
	settings := footerGear
	if c.Settings.End > 1 {
		settings += " " + tr(t, "Settings", "设置")
	}
	settings = paint(settings, Variant(ctx.SettingsHover, t.Accent, t.Muted))
	var usage string
	if !c.Usage.Empty() {
		if len(ctx.Usage) == 0 {
			usage = paint(footerMore, t.Muted)
		} else {
			usage = planUsageLine(ctx.Usage, c.Usage.End-c.Usage.Start, t)
		}
	}
	return settings + strings.Repeat(" ", inner-ansi.StringWidth(settings)-ansi.StringWidth(usage)) + usage
}
