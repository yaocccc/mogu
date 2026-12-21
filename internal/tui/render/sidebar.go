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

// New session row at regular height with no project path.
// Use SidebarGeometry for hit tests.
const SidebarNewRow = 2

// The sidebar abbreviates paths using the daemon host's home and lists
// live sessions from all projects.
// The message header shows the Git branch.

// Each history entry occupies one row.
const SidebarHistoryRows = 1

type SessionRow struct {
	ID, Name, Status  string
	Host, Project     string // Host: the daemon, shown before the project
	Elapsed, Backend  string
	Selected, Hovered bool
}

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

	History            []string
	HistoryAge         []string
	ResumeKey          string
	Draft, ResumeHover bool
	HistoryHovered     []bool
	HistoryOffset      int
	HistoryDepth       []int
	// RECENTS: working titles sweep with Frame; input shows a question mark.
	HistoryStatus                        []string
	HistoryTabs                          map[int]int
	OpenCount, OpenOffset                int
	Plugins                              []view.PluginCard
	PluginState                          *DisplayState
	PluginTime                           time.Time
	pluginBody                           *widgetBody
	PluginHoverX, PluginHoverY           int // content-relative column and screen row
	PluginScroll                         int
	Frame                                int // Shared working-message animation frame.
	NewHover                             string
	HomeHover, HomeSelected, NewSelected bool
	NewKey                               string
	// Navigation row to highlight (absolute row plus one; zero for none).
	// History rows and cards use their hover flags instead.
	FocusRow int
	// Mogu: the daemon host's home directory, for "~" abbreviation.
	Home string
}
type SidebarLayout struct {
	ProjectRow, OpenHeader, HistoryHeader int
	OpenStart, OpenCount, OpenOffset      int
	// UsageRow is the pinned footer row (daemon selector and plan usage; see
	// SidebarFooterGeometry), or -1 when the sidebar is too low.
	NewRow, HomeRow, Capacity, UsageRow                            int
	HistoryStart, HistoryCount, HistoryOffset                      int
	PluginRow, PluginStart, PluginCount, PluginOffset, PluginTotal int
}

func SidebarGeometry(height int, context SidebarContext) SidebarLayout {
	const projectRow = 0 // The sidebar has no top or bottom padding.
	pathRows := Variant(context.ProjectCwd != "", 1, 0)
	// Compress the two blank hit rows before sacrificing session cards.
	gap := Variant(height >= 12, 1, 0)
	newRow := SidebarNewRow - 1 + pathRows + gap
	homeRow := newRow + 1 + gap
	bottom := max(0, height)
	// The footer is pinned to the last row, outside every scrolling list.
	usageRow := -1
	if bottom >= 5 && bottom-1 > homeRow {
		bottom--
		usageRow = bottom
	}
	historyStart := homeRow + 1 + gap
	// A lone checklist sits directly between the dividers, even with one task.
	divider := Variant(usageRow >= 0, 1, 0)
	room := bottom - divider - historyStart - 9 - min(1, len(context.History))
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
	// Compress section chrome before crowding out either list.
	room = max(0, end-historyStart)
	reserve := min(context.OpenCount, 2)*SidebarSessionRows + min(len(context.History), 4)
	chrome := min(2, max(0, room-reserve)/2)
	if gap == 0 {
		chrome = 0
	}
	openHeader, historyHeader := -1, -1
	if chrome > 0 {
		openHeader = historyStart
	}
	openStart := historyStart + chrome
	room -= 2 * chrome
	// Share the viewport; unused card space goes back to history.
	openCount := min(10, context.OpenCount, max(0, room-min(len(context.History), room/2))/SidebarSessionRows)
	if context.OpenCount > 0 && room >= SidebarSessionRows {
		openCount = max(1, openCount)
	}
	historyStart = openStart + openCount*SidebarSessionRows
	// Keep history targets stationary as the first few sessions open,
	// but never take space away from the ten-row history viewport.
	if room >= 10+3*SidebarSessionRows && openCount > 0 && len(context.History) > 0 {
		historyStart = max(historyStart, openStart+3*SidebarSessionRows)
	} else if openCount > 0 && end-historyStart-chrome > 10 {
		historyStart++
	}
	if chrome > 0 {
		historyHeader = historyStart
		historyStart += chrome
	}
	capacity := min(10, max(0, end-historyStart))
	historyCount := min(len(context.History), capacity)
	if newRow >= end {
		newRow = -1
	}
	if homeRow >= end {
		homeRow = -1
	}
	return SidebarLayout{
		OpenHeader: openHeader, HistoryHeader: historyHeader,
		OpenStart: openStart, OpenCount: openCount, OpenOffset: min(max(0, context.OpenOffset), context.OpenCount-openCount),
		ProjectRow: projectRow, UsageRow: usageRow,
		PluginRow: pluginRow, PluginStart: pluginRow + 1, PluginCount: pluginCount, PluginTotal: pluginTotal,
		PluginOffset: min(max(0, context.PluginScroll), pluginTotal-pluginCount),
		HistoryStart: historyStart, HistoryCount: historyCount,
		HistoryOffset: min(max(0, context.HistoryOffset), max(0, len(context.History)-historyCount)),
		NewRow:        newRow, HomeRow: homeRow,
		Capacity: capacity,
	}
}

// NewHit includes only the blank padding reserved around New session.
func (l SidebarLayout) NewHit(y int) bool {
	if l.NewRow < 0 {
		return false
	}
	return y == l.NewRow || l.HomeRow == l.NewRow+2 && (y == l.NewRow-1 || y == l.NewRow+1)
}

func (l SidebarLayout) HomeHit(y int) bool {
	return l.HomeRow >= 0 && (y == l.HomeRow || l.HomeRow == l.NewRow+2 && y == l.HomeRow+1 && y != l.UsageRow)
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
func sidebarListScroll(line string, width, row, offset, visible, total int) string {
	return line + strings.Repeat(" ", max(0, width-ansi.StringWidth(line))+1) + sidebarScrollMark(row, offset, visible, total)
}

func sidebarScrollMark(row, offset, visible, total int) string {
	thumb := max(1, visible*visible/total)
	start := offset * (visible - thumb) / (total - visible)
	mark := Variant(row >= start && row < start+thumb, "┃", "│")
	return ScrollbarMark(mark)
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
	v := sidebarView{ctx: ctx, theme: theme, layout: SidebarGeometry(height, ctx), inner: inner, width: width, height: height, padding: padding, rows: make([]string, 0, height)}
	v.project()
	v.nav(v.layout.NewRow, false, ctx.NewSelected, ctx.NewHover, ctx.NewKey)
	v.nav(v.layout.HomeRow, true, ctx.HomeSelected, Variant(ctx.HomeHover, SidebarNewChat, ""), "")
	v.section(v.layout.OpenHeader, v.layout.OpenStart, tr(theme, "Open", "已打开"), fmt.Sprint(len(sessions)), false)
	v.open(sessions)
	v.section(v.layout.HistoryHeader, v.layout.HistoryStart, tr(theme, "Recents", "最近会话"), cmp.Or(ctx.ResumeKey, "⌕"), ctx.ResumeHover)
	v.history()
	v.plugins()
	return v.finish(), v.buttons
}

type sidebarView struct {
	ctx                                  SidebarContext
	theme                                config.Theme
	layout                               SidebarLayout
	inner, width, height, padding, cells int
	rows                                 []string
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
	return v.cell(paint(strings.Repeat("─", v.inner), v.theme.Border))
}

func (v *sidebarView) nav(y int, home, selected bool, hover, key string) {
	if y < 0 {
		return
	}
	v.padTo(y)
	line := navRowWithDraft(v.inner, home, selected, hover, key, v.theme, !home && v.ctx.Draft)
	if selected && v.padding > 0 && v.inner > 0 {
		line = workbenchStyle("▎", sidebarAccent(v.theme), false) + line
		v.cells++
		v.rows = append(v.rows, rowHighlight(line, v.width-1, v.theme))
		return
	}
	if hover != "" {
		line = rowHighlight(line, v.inner, v.theme)
	}
	v.rows = append(v.rows, v.cell(line))
}

func (v *sidebarView) section(y, start int, label, detail string, hover bool) {
	if y < 0 {
		return
	}
	v.padTo(y)
	room := v.inner - ansi.StringWidth(detail)
	if room <= ansi.StringWidth(label) {
		detail = ""
		room = v.inner
	}
	title := workbenchStyle(fit(label, room), sidebarAccent(v.theme), true)
	line := title + strings.Repeat(" ", max(0, room-ansi.StringWidth(title))) + paint(detail, v.theme.Muted)
	if hover {
		line = rowHighlight(line, v.inner, v.theme)
	}
	v.rows = append(v.rows, v.cell(line))
	if start > y+1 {
		v.rows = append(v.rows, v.separator())
	}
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
	contentWidth, scrollbar := v.listWidth(len(v.ctx.History), v.layout.HistoryCount)
	for row := 0; row < historyRows; row++ {
		i := v.layout.HistoryOffset + row/SidebarHistoryRows
		hovered := at(v.ctx.HistoryHovered, i)
		depth, status := at(v.ctx.HistoryDepth, i), at(v.ctx.HistoryStatus, i)
		age := at(v.ctx.HistoryAge, i)
		room := contentWidth
		if age != "" && room >= 14+len(age) {
			room -= len(age) + 1
		} else {
			age = ""
		}
		line := sidebarHistoryRow(v.ctx.History[i], room, depth, status, v.ctx.Frame)
		if age != "" {
			line += strings.Repeat(" ", max(1, room+1-ansi.StringWidth(line))) + paint(age, v.theme.Dim)
		}

		if scrollbar {
			line = sidebarListScroll(line, contentWidth, row, v.layout.HistoryOffset, v.layout.HistoryCount, len(v.ctx.History))
		}
		if hovered {
			line = rowHighlight(line, v.inner, v.theme)
		}
		v.rows = append(v.rows, v.cell(line))
	}
}

func (v *sidebarView) open(sessions []SessionRow) {
	v.padTo(v.layout.OpenStart)
	openWidth, scrollOpen := v.listWidth(len(sessions), v.layout.OpenCount)
	for i, card := range sidebarSessionCards(sessions[v.layout.OpenOffset:], openWidth, v.layout.OpenCount*SidebarSessionRows, v.theme, v.ctx.Frame) {
		if scrollOpen {
			gutter := " " + sidebarScrollMark(i/SidebarSessionRows, v.layout.OpenOffset, v.layout.OpenCount, len(sessions))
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
			line = sidebarListScroll(line, width, row, l.PluginOffset, l.PluginCount, l.PluginTotal)
		}
		v.rows = append(v.rows, v.cell(line))
	}
}

func (v *sidebarView) finish() []string {
	v.padTo(v.height)
	v.rows = v.rows[:v.height]
	if v.layout.UsageRow >= 0 {
		if v.layout.PluginCount > 0 {
			v.rows[v.layout.UsageRow-1] = v.separator()
		}
		v.rows[v.layout.UsageRow] = v.cell(SidebarFooterLine(v.ctx, v.inner, v.theme))
	}
	SidebarDivider(v.rows, v.ctx.OnLeft, v.theme)
	return v.rows
}

// SidebarDivider adds the same single-column boundary to either side pane.
func SidebarDivider(rows []string, onLeft bool, theme config.Theme) {
	divider := make([]string, len(rows))
	mark := paint("│", theme.Border)
	for i := range divider {
		divider[i] = mark
	}
	for i, line := range frames.Gradient("sidebar", divider, 1, theme) {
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
		return workbenchStyle(line, Variant(i < len(nameRows), workbenchText, workbenchMuted), false)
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
// on the left and plan usage right-aligned after it. Both rendering and hit
// tests use it.
type SidebarFooterCells struct {
	Daemon, Usage FooterRange
}

const (
	footerDaemonDot   = "●"
	footerDaemonArrow = "›"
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
	padding := inner - c.Daemon.End - ansi.StringWidth(usage)
	return daemon + strings.Repeat(" ", max(0, padding)) + usage
}
