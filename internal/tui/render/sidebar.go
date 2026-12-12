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
	Project, Elapsed  string
	Backend           string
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
	NewRow, Capacity, UsageRow                            int
	HistoryRow, HistoryStart, HistoryCount, HistoryOffset int
	TodoRow, TodoStart, TodoCount, TodoOffset             int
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
	// Reserve a divider above the footer only when the plan itself fits.
	divider := Variant(usageRow >= 0, 1, 0)
	room := bottom - divider - historyStart - 9 - min(1, len(context.History))
	todoCount := min(10, len(context.Todo), max(0, room))
	todoRow, end := -1, bottom
	if todoCount > 0 {
		todoRow = bottom - divider - todoCount - 1
		end = todoRow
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
		TodoRow: todoRow, TodoStart: todoRow + 1, TodoCount: todoCount,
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
	if width <= 0 || height <= 0 {
		return ""
	}
	ctx := at(contexts, 0)
	ctx.OpenCount = len(sessions)
	start, inner := SidebarContentBounds(width, ctx.OnLeft)
	padding := start
	if !ctx.OnLeft {
		padding-- // The leading divider is added after laying out the cells.
	}
	v := sidebarView{ctx: ctx, theme: theme, layout: SidebarGeometry(height, ctx), inner: inner, width: width, height: height, padding: padding, rows: make([]string, 0, height)}
	v.project()
	v.history()
	v.open(sessions)
	v.todo()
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
			step := v.ctx.Todo[v.layout.TodoOffset+row]
			number := fmt.Sprintf("%*d.", digits, v.layout.TodoOffset+row+1)
			goal := oneLine(step.Goal)
			var line string
			switch step.Status {
			case "in_progress":
				// Keep the marker and number dim; sweep only the task text.
				line = paint("○ "+number+" ", visualDim(v.theme)) + animateTodoText(goal, v.ctx.TodoFrame)
			case "pending":
				line = paint("○ "+number+" "+goal, visualDim(v.theme))
			default:
				done := step.Status == "completed"
				mark := paint(Variant(done, "✓", "○"), Variant(done, v.theme.Success, v.theme.Muted))
				line = mark + " " + paint(number, v.theme.Muted) + " " + paint(goal, Variant(done, v.theme.Muted, v.theme.Text))
			}
			line = fit(line, contentWidth)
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

func (v *sidebarView) finish() string {
	v.padTo(v.height)
	v.rows = v.rows[:v.height]
	if v.layout.UsageRow >= 0 {
		if v.layout.TodoCount > 0 {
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
			v.rows[i] = v.rows[i] + line
		} else {
			v.rows[i] = line + v.rows[i]
		}
	}
	return strings.Join(v.rows, "\n")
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
	horizontal := strings.Repeat("─", max(0, width-2))
	top, bottom := "┌"+horizontal+"┐", "└"+horizontal+"┘"
	left, right, inner := "│ ", " │", max(0, width-4)
	if rounded {
		top, bottom = "╭"+horizontal+"╮", "╰"+horizontal+"╯"
	} else if width == 1 {
		left = "│"
		top, bottom, right = "┌", "└", ""
	} else if width < 4 {
		left, right, inner = "│", "│", width-2
	}
	rows := make([]string, len(body)+2)
	rows[0], rows[len(rows)-1] = top, bottom
	for i, s := range body {
		line := fit(s, inner)
		line += strings.Repeat(" ", max(0, inner-ansi.StringWidth(line)))
		if style != nil {
			line = style(i, line)
		}
		rows[i+1] = left + line + right
	}
	return frames.Gradient("sidebar", rows, width, theme)
}
