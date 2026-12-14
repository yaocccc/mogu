package render

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
	"github.com/yaocccc/mogu/internal/view"
)

// Default navigation rows with no project path or history entries.
// Use SidebarGeometry for hit tests.
const SidebarNewRow = 3
const SidebarHistoryStart = 2

// Ported from pi-goui internal/core/render/sidebar.go. Mogu differences: no
// Git fields (the editor footer shows the branch), paths
// are abbreviated with the daemon host's home, and the running picker
// shows live sessions from every project.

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
	Usage  []PlanQuota // signed-in plans; empty leaves the footer's middle blank
	// Connected colors the footer's daemon dot: green when connected, the
	// error color otherwise.
	Connected bool
	// DaemonName is the user's name for the daemon, shown as "● name ›".
	DaemonName   string
	ProjectName  string
	ProjectCwd   string
	ProjectCount int

	History        []string
	HistoryHovered []bool
	HistoryOffset  int
	HistoryDepth   []int
	// RECENTS: working titles sweep with TodoFrame; input shows a question mark.
	HistoryStatus         []string
	HistoryTabs           map[int]int
	OpenCount, OpenOffset int
	Plugins               []view.PluginCard
	PluginScroll          int
	Todo                  []view.PlanStep
	TodoScroll            int    // Rows back from the latest steps; zero follows the end.
	TodoFrame             int    // Shared working-message animation frame.
	TodoHovered           int    // Hovered step's absolute index plus one; zero for none.
	NewHover              string // Pointer on the New session row: "chat", "more" or "".
	// Navigation row to highlight (absolute row plus one; zero for none).
	// History rows and cards use their hover flags instead.
	FocusRow int
	// Mogu: the daemon host's home directory, for "~" abbreviation.
	Home string
}
type SidebarLayout struct {
	ProjectRow                       int
	OpenStart, OpenCount, OpenOffset int
	// UsageRow is the pinned footer row (daemon selector and plan usage; see
	// SidebarFooterGeometry), or -1 when the sidebar is too low.
	NewRow, Capacity, UsageRow                                     int
	HistoryRow, HistoryStart, HistoryCount, HistoryOffset          int
	TodoRow, TodoStart, TodoCount, TodoOffset                      int
	PluginRow, PluginStart, PluginCount, PluginOffset, PluginTotal int
}

func SidebarGeometry(height int, context SidebarContext) SidebarLayout {
	const projectRow = 0 // The sidebar has no top or bottom padding.
	pathRows := Variant(context.ProjectCwd != "", 1, 0)
	firstNewRow := SidebarNewRow + pathRows
	bottom := max(0, height)
	// The footer is pinned to the last row, outside every scrolling list.
	usageRow := -1
	if bottom-1 > firstNewRow {
		bottom--
		usageRow = bottom
	}
	historyStart := SidebarHistoryStart + pathRows
	// Budget the plan first. A plugin panel needs its own divider and at
	// least two content rows (a title and one line of text).
	divider := Variant(usageRow >= 0, 1, 0)
	room := bottom - divider - historyStart - 9 - min(1, len(context.History))
	todoCount := min(10, len(context.Todo), max(0, room))
	pluginTotal := 0
	for _, card := range context.Plugins {
		pluginTotal += 2 + strings.Count(card.Text, "\n")
	}
	pluginCount := min(6, pluginTotal, room-todoCount-Variant(todoCount > 0, 1, 0))
	if pluginCount < 2 {
		pluginCount = 0
	}
	todoRow, pluginRow, end := -1, -1, bottom
	if todoCount+pluginCount > 0 {
		end -= divider
	}
	if pluginCount > 0 {
		end -= pluginCount + 1
		pluginRow = end
	}
	if todoCount > 0 {
		end -= todoCount + 1
		todoRow = end
	}
	// Leave room for at least one complete session card.
	reserve := Variant(context.OpenCount > 0, 2+SidebarSessionRows, 1)
	capacity := min(10, max(0, end-firstNewRow-reserve))
	historyCount := min(len(context.History), capacity)
	newRow := firstNewRow + historyCount*SidebarHistoryRows
	openStart := newRow + 2
	openCount := min(10, context.OpenCount, max(0, end-openStart)/SidebarSessionRows)
	if newRow >= end {
		newRow = -1
	}
	return SidebarLayout{
		OpenStart: openStart, OpenCount: openCount, OpenOffset: min(max(0, context.OpenOffset), context.OpenCount-openCount),
		ProjectRow: projectRow, UsageRow: usageRow,
		PluginRow: pluginRow, PluginStart: pluginRow + 1, PluginCount: pluginCount, PluginTotal: pluginTotal,
		PluginOffset: min(max(0, context.PluginScroll), pluginTotal-pluginCount),
		TodoRow:      todoRow, TodoStart: todoRow + 1, TodoCount: todoCount,
		TodoOffset: max(0, len(context.Todo)-todoCount-max(0, context.TodoScroll)),
		HistoryRow: historyStart - 1, HistoryStart: historyStart, HistoryCount: historyCount,
		HistoryOffset: min(max(0, context.HistoryOffset), max(0, len(context.History)-historyCount)),
		NewRow:        newRow,
		Capacity:      capacity,
	}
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
	if width <= 0 || height <= 0 {
		return nil
	}
	ctx.OpenCount = len(sessions)
	start, inner := SidebarContentBounds(width, ctx.OnLeft)
	padding := start - Variant(ctx.OnLeft, 0, 1) // The divider is added after layout.
	v := sidebarView{ctx: ctx, theme: theme, layout: SidebarGeometry(height, ctx), inner: inner, width: width, height: height, padding: padding, rows: make([]string, 0, height)}
	v.project()
	v.history()
	v.open(sessions)
	v.todo()
	v.plugins()
	return v.finish()
}

type sidebarView struct {
	ctx                                  SidebarContext
	theme                                config.Theme
	layout                               SidebarLayout
	inner, width, height, padding, cells int
	rows                                 []string
}

func (v *sidebarView) cell(s string) string {
	s = fit(s, v.inner)
	if v.cells+1 == v.ctx.FocusRow && s != "" {
		s = rowHighlight(s, v.inner)
	}
	v.cells++
	return strings.Repeat(" ", v.padding) + s + strings.Repeat(" ", max(0, v.width-1-v.padding-ansi.StringWidth(s)))
}
func (v *sidebarView) separator() string {
	return v.cell(paint(strings.Repeat("─", v.inner), v.theme.Border))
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
		v.rows = append(v.rows, v.cell(paint(oneLine(DisplayPath(v.ctx.ProjectCwd, v.ctx.Home)), v.theme.Dim)))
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
		line := sidebarHistoryRow(v.ctx.History[i], contentWidth, depth, status, v.ctx.TodoFrame)

		if scrollbar {
			line = sidebarListScroll(line, contentWidth, row, v.layout.HistoryOffset, v.layout.HistoryCount, len(v.ctx.History))
		}
		if hovered {
			line = rowHighlight(line, v.inner)
		}
		v.rows = append(v.rows, v.cell(line))
	}
}

func (v *sidebarView) open(sessions []SessionRow) {
	if v.layout.NewRow != len(v.rows) {
		v.rows = append(v.rows, v.cell(""))
	}
	v.rows = append(v.rows, v.cell(sidebarNewRow(v.inner, v.ctx.NewHover, v.theme)), v.cell(""))
	openWidth, scrollOpen := v.listWidth(len(sessions), v.layout.OpenCount)
	for i, card := range sidebarSessionCards(sessions[v.layout.OpenOffset:], openWidth, v.layout.OpenCount*SidebarSessionRows, v.theme, v.ctx.TodoFrame) {
		if scrollOpen {
			gutter := " " + sidebarScrollMark(i/SidebarSessionRows, v.layout.OpenOffset, v.layout.OpenCount, len(sessions))
			s := sessions[v.layout.OpenOffset+i/SidebarSessionRows]
			gutter = cardHighlight(gutter, 2, false, s.Hovered)
			card += strings.Repeat(" ", max(0, openWidth-ansi.StringWidth(card))) + gutter
		}
		v.rows = append(v.rows, v.cell(card))
	}
}

func (v *sidebarView) todo() {
	if v.layout.TodoCount > 0 {
		v.padTo(v.layout.TodoRow)
		v.rows = append(v.rows, v.separator())
		contentWidth, scrollbar := v.listWidth(len(v.ctx.Todo), v.layout.TodoCount)
		digits := len(fmt.Sprint(len(v.ctx.Todo)))
		for row := 0; row < v.layout.TodoCount; row++ {
			i := v.layout.TodoOffset + row
			line := todoLine(v.ctx.Todo[i], i, digits, v.theme, v.ctx.TodoFrame, contentWidth)
			if scrollbar {
				line = sidebarListScroll(line, contentWidth, row, v.layout.TodoOffset, v.layout.TodoCount, len(v.ctx.Todo))
			}
			if v.ctx.TodoHovered == v.layout.TodoOffset+row+1 {
				line = rowHighlight(line, v.inner)
			}
			v.rows = append(v.rows, v.cell(line))
		}
	}
}

func (v *sidebarView) plugins() {
	l := v.layout
	if l.PluginCount == 0 {
		return
	}
	v.padTo(l.PluginRow)
	v.rows = append(v.rows, v.separator())
	width, scroll := v.listWidth(l.PluginTotal, l.PluginCount)
	row := -l.PluginOffset
	add := func(text, color string) {
		if row >= 0 && row < l.PluginCount {
			line := paint(fit(text, width), color)
			if scroll {
				line = sidebarListScroll(line, width, row, l.PluginOffset, l.PluginCount, l.PluginTotal)
			}
			v.rows = append(v.rows, v.cell(line))
		}
		row++
	}
	for _, card := range v.ctx.Plugins {
		add(oneLine(card.Title), v.theme.Accent)
		for line := range strings.SplitSeq(card.Text, "\n") {
			add(Clean(line), v.theme.Text)
		}
		if row >= l.PluginCount {
			break
		}
	}
}

func (v *sidebarView) finish() []string {
	v.padTo(v.height)
	v.rows = v.rows[:v.height]
	if v.layout.UsageRow >= 0 {
		if v.layout.TodoCount > 0 || v.layout.PluginCount > 0 {
			v.rows[v.layout.UsageRow-1] = v.separator()
		}
		v.rows[v.layout.UsageRow] = v.cell(SidebarFooterLine(v.ctx, v.inner, v.theme))
	}
	divider := make([]string, v.height)
	mark := paint("│", v.theme.Border)
	for i := range divider {
		divider[i] = mark
	}
	for i, line := range frames.Gradient("sidebar", divider, 1, v.theme) {
		if v.ctx.OnLeft {
			v.rows[i] += line
		} else {
			v.rows[i] = line + v.rows[i]
		}
	}
	return v.rows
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
