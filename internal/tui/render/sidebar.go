package render

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
	"github.com/yaocccc/mogu/internal/view"
)

// The sidebar abbreviates paths using the daemon host's home and lists
// live sessions from all projects.

// Each history entry occupies one row.
const SidebarHistoryRows = 1

type SessionRow struct {
	ID, Name, Status  string
	Host, Project     string // Host: the daemon, shown before the project
	Elapsed, Backend  string
	Selected, Hovered bool
}

type SidebarHistoryMeta struct {
	Depth  int
	Age    string
	Status string // Working titles sweep with Frame; input shows a question mark.
}

// HistoryPreview is the collapsed Recents window supplied by the controller.
const HistoryPreview = 5

type SidebarContext struct {
	OnLeft bool
	Usage  []PlanQuota // built-in quota meters; see UsageMore for a details-only footer
	// UsageMore marks hover-only detail rows: without meters the footer shows
	// a neutral "…" entry instead of a blank middle.
	UsageMore bool
	// Connected colors the footer's daemon dot: green when connected, the
	// error color otherwise.
	Connected bool
	// DaemonName is the user's name for the daemon, shown as "● name ›".
	DaemonName   string
	ProjectName  string
	ProjectCwd   string
	ProjectCount int

	NewKey, HomeKey, ResumeKey string
	OpenHover, ResumeHover     bool
	HistoryActions             HistoryAction
	HistoryHover               HistoryAction
	HistoryBusy                bool
	History                    []string
	HistoryMeta                []SidebarHistoryMeta
	HistoryHovered             int // One-based history item, zero for none.
	HistoryOffset              int
	Draft                      bool

	OpenCount, OpenOffset                int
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
	// Navigation row to highlight (absolute row plus one; zero for none).
	// History rows and cards use their hover flags instead.
	FocusRow int
	// Mogu: the daemon host's home directory, for "~" abbreviation.
	Home string
}
type SidebarLayout struct {
	navPadding                bool
	HistoryActionRow          int // -1 when hidden
	OpenHeader, HistoryHeader int // -1 when hidden
	emptyRows                 int
	footerRule                bool

	ProjectRow                       int
	OpenStart, OpenCount, OpenOffset int
	// UsageRow is the pinned footer row (daemon selector and plan usage; see
	// SidebarFooterGeometry), or -1 when the sidebar is too low.
	NewRow, HomeRow, UsageRow                                      int
	HistoryStart, HistoryCount, HistoryOffset                      int
	HistoryVisible, HistoryTotal                                   int // Content rows including any gap and actions.
	PluginRow, PluginStart, PluginCount, PluginOffset, PluginTotal int
}

func SidebarGeometry(height int, context SidebarContext) SidebarLayout {
	const projectRow = 0 // The sidebar has no top or bottom padding.
	pathRows := Variant(context.ProjectCwd != "", 1, 0)
	projectEnd := projectRow + 1 + pathRows
	navEnd := projectEnd + 2
	bottom := max(0, height)
	// The footer is pinned to the last row, outside every scrolling list.
	usageRow := -1
	if bottom >= 5 {
		bottom--
		usageRow = bottom
	}
	// Keep the plugin budget independent of how the two lists share space.
	divider := Variant(usageRow >= 0, 1, 0)
	room := bottom - divider - navEnd - 11 - min(1, len(context.History))
	pluginTotal := 0
	if context.pluginBody != nil {
		pluginTotal = len(context.pluginBody.rows)
	} else {
		for _, card := range context.Plugins {
			pluginTotal += 2 + strings.Count(stripCommands(card.Text), "\n")
		}
	}
	pluginCount := min(6, pluginTotal, room)
	if pluginCount < min(2, pluginTotal) {
		pluginCount = 0
	}
	pluginRow, end := -1, bottom
	if pluginCount > 0 {
		end -= divider + pluginCount + 1
		pluginRow = end
	}
	room = max(0, end-navEnd)
	// Reserve a whole active card before allocating the recent window.
	activeRows := min(context.OpenCount, 1) * SidebarSessionRows
	available := max(0, room-activeRows)
	actions := context.HistoryActions&(HistoryMore|HistoryLess) != 0 && len(context.History) > 0
	available = max(0, available-Variant(actions, 1, 0))
	preview := min(len(context.History), HistoryPreview, available)
	spare := available - preview
	// Keep the preview and at least one scrollable row ahead of the divider.
	// Only paint it if the viewport actually reaches the reserved row.
	reserveRule := usageRow >= 0 && pluginCount == 0 && preview > 0 && spare > 0
	if reserveRule {
		spare--
		end--
	}
	take := func(n int) bool {
		if spare < n {
			return false
		}
		spare -= n
		return true
	}
	emptyRows := 0
	if context.OpenCount == 0 && take(1) {
		emptyRows = 1
		if take(2) {
			emptyRows = 3
		}
	}
	showOpen := take(1)
	showHistory := take(1)
	sectionGap := showHistory && take(1)
	padded := take(2)
	openGap := context.OpenCount > 0 && take(1)
	historyGap := showHistory && take(1)
	actionGap := actions && take(1)

	newRow := projectEnd + Variant(padded, 1, 0)
	homeRow := newRow + 1
	openStart := homeRow + 1 + Variant(padded, 1, 0)
	openHeader, historyHeader := -1, -1
	if showOpen {
		openHeader = openStart
		openStart += 1 + Variant(openGap, 1, 0)
	}
	openCount := min(context.OpenCount, 10, min(room, activeRows+spare)/SidebarSessionRows)
	historyStart := openStart + openCount*SidebarSessionRows + emptyRows
	if showHistory {
		historyHeader = historyStart + Variant(sectionGap, 1, 0)
		historyStart = historyHeader + 1 + Variant(historyGap, 1, 0)
	}
	// Expanded pages use the remaining space without moving active cards.
	total := len(context.History) + Variant(actions, 1, 0) + Variant(actionGap, 1, 0)
	visible := min(total, max(0, end-historyStart))
	offset := min(max(0, context.HistoryOffset), total-visible)
	historyCount := min(visible, max(0, len(context.History)-offset))
	actionRow := -1
	if actions && visible > 0 && offset+visible == total {
		actionRow = historyStart + visible - 1
	}
	if newRow >= end {
		newRow = -1
	}
	if homeRow >= end {
		homeRow = -1
	}
	return SidebarLayout{
		footerRule: pluginCount > 0 || reserveRule && historyStart+visible == end,
		emptyRows:  emptyRows, HistoryActionRow: actionRow,
		OpenHeader: openHeader, HistoryHeader: historyHeader,
		OpenStart: openStart, OpenCount: openCount, OpenOffset: min(max(0, context.OpenOffset), context.OpenCount-openCount),
		ProjectRow: projectRow, UsageRow: usageRow,
		PluginRow: pluginRow, PluginStart: pluginRow + 1, PluginCount: pluginCount, PluginTotal: pluginTotal,
		PluginOffset: min(max(0, context.PluginScroll), pluginTotal-pluginCount),
		HistoryStart: historyStart, HistoryCount: historyCount,
		HistoryOffset: offset, HistoryVisible: visible, HistoryTotal: total,
		NewRow: newRow, HomeRow: homeRow, navPadding: padded,
	}
}

// Only the outer padding extends the hit areas of the adjacent navigation rows.
func (l SidebarLayout) NewHit(y int) bool {
	if l.NewRow < 0 {
		return false
	}
	return y == l.NewRow || l.navPadding && y == l.NewRow-1
}

func (l SidebarLayout) HomeHit(y int) bool {
	return l.HomeRow >= 0 && (y == l.HomeRow || l.navPadding && y == l.HomeRow+1 && y < l.OpenStart+l.emptyRows/2 && y != l.UsageRow)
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

// SidebarContentBounds reserves a divider and one cell of padding on each side.
func SidebarContentBounds(width int, onLeft bool) (start, length int) {
	start = min(1, max(0, width-1))
	if !onLeft && width > 0 {
		start++
	}
	return start, max(0, width-3)
}

// sidebarListScroll appends the scroll gutter for a clipped single-row list.
func (v *sidebarView) sidebarListScroll(line string, width, row, offset, visible, total int) string {
	return line + strings.Repeat(" ", max(0, width-ansi.StringWidth(line))+1) + v.sidebarScrollMark(len(v.rows), row, offset, visible, total)
}

func (v *sidebarView) sidebarScrollMark(y, row, offset, visible, total int) string {
	thumb := max(1, visible*visible/total)
	start := offset * (visible - thumb) / (total - visible)
	// Preserve the frame's exact color at this screen row, including gradients.
	mark := v.divider[y]
	if row >= start && row < start+thumb {
		return strings.Replace(mark, "│", "┃", 1)
	}
	return mark
}

// Sidebar draws its divider on the edge facing the main pane.
func Sidebar(sessions []SessionRow, theme config.Theme, width, height int, contexts ...SidebarContext) string {
	return strings.Join(SidebarRows(sessions, theme, width, height, at(contexts, 0)), "\n")
}

// SidebarRows lets the compositor use the finished rows without joining
// and then splitting an entire styled sidebar on every frame.
func SidebarRows(sessions []SessionRow, theme config.Theme, width, height int, ctx SidebarContext) []string {
	rows, _ := SidebarRowsWithButtons(sessions, theme, width, height, ctx)
	return rows
}

// SidebarRowsWithButtons lays out the rows and their hit targets together.
func SidebarRowsWithButtons(sessions []SessionRow, theme config.Theme, width, height int, ctx SidebarContext) ([]string, []PluginButton) {
	if width <= 0 || height <= 0 {
		return nil, nil
	}
	ctx.OpenCount = len(sessions)
	start, inner := SidebarContentBounds(width, ctx.OnLeft)
	if ctx.pluginBody == nil {
		ctx.LayoutPlugins(inner, height, theme)
	}
	padding := start - Variant(ctx.OnLeft, 0, 1) // The divider is added after layout.
	v := sidebarView{ctx: ctx, theme: theme, colors: sessionPalette(theme), layout: SidebarGeometry(height, ctx), inner: inner, width: width, height: height, padding: padding, rows: make([]string, 0, height)}
	v.divider = sidebarDividerLines(height, theme)
	v.project()
	v.nav(v.layout.NewRow, ctx.NewKey, ctx.NewSelected, ctx.NewHover)
	v.nav(v.layout.HomeRow, ctx.HomeKey, ctx.HomeSelected, ctx.HomeHover)
	v.nav(v.layout.OpenHeader, "", false, ctx.OpenHover)
	v.open(sessions)

	v.nav(v.layout.HistoryHeader, ctx.ResumeKey, false, ctx.ResumeHover)
	v.history()
	v.plugins()
	return v.finish(), v.buttons
}

type sidebarView struct {
	ctx                                  SidebarContext
	theme                                config.Theme
	colors                               sessionColors
	layout                               SidebarLayout
	inner, width, height, padding, cells int
	rows, divider                        []string
	buttons                              []PluginButton
}

func (v *sidebarView) cell(s string) string {
	v.cells++
	// Most rows already fit. Measure them once for both clipping and padding.
	n := ansi.StringWidth(s)
	if n > v.inner || v.inner == 0 {
		s = fit(s, v.inner)
		n = ansi.StringWidth(s)
	}
	if v.cells == v.ctx.FocusRow && s != "" {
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
	// Like active cards, only hover extends into the scrollbar gutter.
	width, _ := v.listWidth(v.ctx.OpenCount, v.layout.OpenCount)
	key = oneLine(key)
	keyWidth := ansi.StringWidth(key)
	if keyWidth+6 > width {
		key, keyWidth = "", 0
	}
	room := width - keyWidth - Variant(key != "", 2, 0)
	var line string
	switch y {
	case v.layout.OpenHeader:
		line = workbenchStyle(fit(tr(v.theme, "Active", "活跃会话"), room), v.colors.accent, false)
	case v.layout.HistoryHeader:
		line = workbenchStyle(fit(tr(v.theme, "Recents", "最近会话"), room), v.colors.accent, false)
	default:
		home := y == v.layout.HomeRow
		line = navRow(room, home, selected, hover, v.theme, !home && v.ctx.Draft)
	}
	line += strings.Repeat(" ", max(0, room-ansi.StringWidth(line)))
	if key != "" {
		line += " " + workbenchStyle(key, workbenchColor(visualDim(v.theme)), false) + " "
	}
	// Include the existing left padding in the highlight, not the right margin.
	v.cells++
	highlight := hover || v.cells == v.ctx.FocusRow
	span := v.padding + Variant(highlight, v.inner, width)
	line = cardHighlight(strings.Repeat(" ", v.padding)+line, span, selected, highlight, v.theme)
	v.rows = append(v.rows, line+strings.Repeat(" ", max(0, v.width-1-span)))
}

func (v *sidebarView) project() {
	title := func(s string) string {
		return lipgloss.NewStyle().Foreground(lipgloss.Color(v.theme.Text)).Bold(true).Render(s)
	}
	name := cmp.Or(oneLine(v.ctx.ProjectName), tr(v.theme, "Select…", "选择…"))
	suffix := fmt.Sprintf("%d ⌄", v.ctx.ProjectCount)
	remaining := v.inner - ansi.StringWidth(suffix)
	label := title(fit(name, remaining-1))
	v.rows = append(v.rows, v.cell(label+strings.Repeat(" ", max(0, remaining-ansi.StringWidth(label)))+paint(suffix, v.theme.Dim)))
	if v.ctx.ProjectCwd != "" {
		path := oneLine(DisplayPath(v.ctx.ProjectCwd, v.ctx.Home))
		v.rows = append(v.rows, v.cell(paint(fit(path, v.inner), v.theme.Dim)))
	}
}

func (v *sidebarView) padTo(row int) {
	for len(v.rows) < row {
		v.rows = append(v.rows, v.cell(""))
	}
}

// A scrollable list reserves one spacer and one scrollbar cell.
func (v *sidebarView) listWidth(total, visible int) (int, bool) {
	scroll := total > visible && v.inner >= 2
	return Variant(scroll, v.inner-2, v.inner), scroll
}

func (v *sidebarView) history() {
	v.padTo(v.layout.HistoryStart)

	historyRows := v.layout.HistoryCount * SidebarHistoryRows
	l := v.layout
	for row := 0; row < historyRows; row++ {
		i := v.layout.HistoryOffset + row/SidebarHistoryRows
		hovered := v.ctx.HistoryHovered == i+1
		meta := at(v.ctx.HistoryMeta, i)
		age := meta.Age
		room := v.inner
		if age != "" && room >= 14+len(age) {
			room -= len(age) + 1 + ActiveSessionRightPadding
		} else {
			age = ""
		}
		line := v.colors.historyRow(v.ctx.History[i], room, meta.Depth, meta.Status, v.ctx.Frame)
		if age != "" {
			line += strings.Repeat(" ", max(1, room+1-ansi.StringWidth(line))) + paint(age, v.theme.Dim)
		}

		if hovered {
			line = rowHighlight(line, v.inner, v.theme)
		}
		v.rows = append(v.rows, v.cell(line))
	}
	// The gap can enter the viewport one row before the buttons.
	for row := historyRows; row < l.HistoryVisible; row++ {
		line := ""
		if l.HistoryStart+row == l.HistoryActionRow {
			line = v.historyActions()
		}
		v.rows = append(v.rows, v.cell(line))
	}

}

func (v *sidebarView) open(sessions []SessionRow) {
	v.padTo(v.layout.OpenStart)
	if len(sessions) == 0 {
		space := v.layout.emptyRows
		label := tr(v.theme, "No active sessions", "暂无活跃会话")
		if pad := v.inner - ansi.StringWidth(label); space > 0 && pad >= 0 {
			v.padTo(v.layout.OpenStart + space/2)
			v.rows = append(v.rows, v.cell(strings.Repeat(" ", pad/2)+paint(label, v.theme.Muted)))
		}
		return
	}
	openWidth, scrollOpen := v.listWidth(len(sessions), v.layout.OpenCount)
	for i, card := range v.sessionCards(sessions[v.layout.OpenOffset:], openWidth, v.layout.OpenCount*SidebarSessionRows) {
		if scrollOpen {
			gutter := " " + v.sidebarScrollMark(v.layout.OpenStart+i, i/SidebarSessionRows, v.layout.OpenOffset, v.layout.OpenCount, len(sessions))
			s := sessions[v.layout.OpenOffset+i/SidebarSessionRows]
			gutter = cardHighlight(gutter, 2, false, s.Hovered, v.theme)
			card += strings.Repeat(" ", max(0, openWidth-ansi.StringWidth(card))) + gutter
		}
		v.rows = append(v.rows, v.cell(card))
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
	v.padTo(v.height)
	v.rows = v.rows[:v.height]
	if v.layout.UsageRow >= 0 {
		if v.layout.footerRule {
			v.rows[v.layout.UsageRow-1] = v.separator()
		}
		v.rows[v.layout.UsageRow] = v.cell(SidebarFooterLine(v.ctx, v.inner, v.theme))
	}
	// Put the scrollbar in the outermost column, sharing the divider on
	// left sidebars and using the outside padding on right sidebars.
	l := v.layout
	if l.HistoryTotal > l.HistoryVisible && v.inner > 0 {
		for row := range l.HistoryVisible {
			y := l.HistoryStart + row
			mark := v.sidebarScrollMark(y, row, l.HistoryOffset, l.HistoryVisible, l.HistoryTotal)
			if v.ctx.OnLeft {
				v.divider[y] = mark
			} else {
				v.rows[y] = strings.TrimSuffix(v.rows[y], " ") + mark
			}
		}
	}
	joinSidebarDivider(v.rows, v.divider, v.ctx.OnLeft)
	return v.rows
}

// SidebarDivider adds the same single-column boundary to either side pane.
func SidebarDivider(rows []string, onLeft bool, theme config.Theme) {
	joinSidebarDivider(rows, sidebarDividerLines(len(rows), theme), onLeft)
}

func sidebarDividerLines(height int, theme config.Theme) []string {
	divider := make([]string, height)
	mark := paint("│", theme.Border)
	for i := range divider {
		divider[i] = mark
	}
	return frames.Gradient("sidebar", divider, 1, theme)
}

func joinSidebarDivider(rows, divider []string, onLeft bool) {
	for i, line := range divider {
		if onLeft {
			rows[i] += line
		} else {
			rows[i] = line + rows[i]
		}
	}
}

// SidebarHoverText shares the RECENTS hover palette with sidebar-style popups.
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

// SidebarFooterCells locates the pinned footer's targets: the daemon selector
// on the left, then plan usage and settings on the right. Rendering and hit
// tests use it.
type SidebarFooterCells struct {
	Daemon, Usage, Settings FooterRange
}

const (
	footerDaemonDot   = "●"
	footerDaemonArrow = "›"
	footerGear        = "󰒓"
)

// SidebarFooterGeometry lays out a footer of inner content cells. The
// optional name is the daemon's display name ("● name ›"); with plans the
// name is truncated so the usage slot keeps room for its compact percentages.
func SidebarFooterGeometry(inner int, quotas []PlanQuota, name ...string) SidebarFooterCells {
	c, _ := footerLayout(inner, quotas, false, name...)
	return c
}

// SidebarFooterCellsFor is SidebarFooterGeometry for a full context, including
// a hover-only detail entry.
func SidebarFooterCellsFor(inner int, ctx SidebarContext) SidebarFooterCells {
	c, _ := footerLayout(inner, ctx.Usage, ctx.UsageMore, ctx.DaemonName)
	return c
}

// footerMore is the neutral entry of a footer that has only hover details.
const footerMore = "…"

// footerLayout also returns the daemon name as fitted into its range.
func footerLayout(inner int, quotas []PlanQuota, more bool, names ...string) (SidebarFooterCells, string) {
	var c SidebarFooterCells
	usage := len(quotas) > 0 || more
	// Keep the selector and first meter (or details entry) on narrow rows.
	minWidth := 3
	if len(quotas) > 0 {
		minWidth += 1 + len(quotaPercent(quotas[0].RemainingPercent))
	} else if more {
		minWidth += 1 + ansi.StringWidth(footerMore)
	}
	gear := ansi.StringWidth(footerGear)
	if inner >= minWidth+gear {
		c.Settings = FooterRange{max(minWidth, inner-gear-2), inner}
		inner = c.Settings.Start
	}
	switch {
	case inner >= 3: // "● ›" or "● name ›", then plan usage
		name := oneLine(at(names, 0))
		room := inner - 3 // cells beyond "● ›"
		if len(quotas) > 0 {
			room -= 1 + min(planUsageMinWidth(quotas), max(0, room-1)/2*2)
		} else if more {
			room -= 1 + min(ansi.StringWidth(footerMore), max(0, room-1))
		}
		if name != "" && room >= 2 { // " " plus at least one cell of name
			name = strings.TrimPrefix(fit(" "+name, room), " ")
		} else {
			name = ""
		}
		w := 3
		if name != "" {
			w = 2 + ansi.StringWidth(" "+name+" ")
		}
		c.Daemon = FooterRange{0, w}
		if usage && inner-(w+1) > 0 {
			c.Usage = FooterRange{w + 1, inner}
		}
		return c, name
	case inner >= 1:
		c.Daemon = FooterRange{0, 1}
	}
	return c, ""
}

// SidebarFooterLine renders the footer at exactly the cells reported by
// SidebarFooterCellsFor(inner, ctx). The daemon dot is
// green while connected and uses the error color otherwise.
func SidebarFooterLine(ctx SidebarContext, inner int, t config.Theme) string {
	c, name := footerLayout(inner, ctx.Usage, ctx.UsageMore, ctx.DaemonName)
	if inner <= 0 {
		return ""
	}
	dot := Variant(ctx.Connected, t.Success, t.Error)
	daemon := paint(footerDaemonDot, dot)
	if c.Daemon.End >= 3 {
		switch {
		case name == "":
			daemon += " "
		case c.Daemon.End == 4+ansi.StringWidth(name):
			daemon += " " + paint(name, t.Text) + " "
		default:
			// An SGR inside a cluster spanning a separator changes its width.
			daemon += paint(" "+name+" ", t.Text)
		}
		daemon += paint(footerDaemonArrow, t.Muted)
	}
	var usage string
	if !c.Usage.Empty() {
		if len(ctx.Usage) == 0 {
			usage = paint(footerMore, t.Muted)
		} else {
			usage = PlanUsageLine(ctx.Usage, c.Usage.End-c.Usage.Start, t)
		}
	}
	var settings string
	if !c.Settings.Empty() {
		settings = strings.Repeat(" ", c.Settings.End-c.Settings.Start-ansi.StringWidth(footerGear)) +
			paint(footerGear, Variant(ctx.SettingsHover, t.Accent, t.Muted))
		inner = c.Settings.Start
	}
	padding := inner - c.Daemon.End - ansi.StringWidth(usage)
	return daemon + strings.Repeat(" ", max(0, padding)) + usage + settings
}
