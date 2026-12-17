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
	Usage  []PlanQuota // plugin footer meters; empty leaves the footer's middle blank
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

	History        []string
	HistoryHovered []bool
	HistoryOffset  int
	HistoryDepth   []int
	// RECENTS: working titles sweep with Frame; input shows a question mark.
	HistoryStatus              []string
	HistoryTabs                map[int]int
	OpenCount, OpenOffset      int
	Plugins                    []view.PluginCard
	PluginActions              bool
	PluginHoverX, PluginHoverY int // content-relative column and screen row
	PluginScroll               int
	Frame                      int    // Shared working-message animation frame.
	NewHover                   string // Pointer on the New session row: "chat", "more" or "".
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
	HistoryStart, HistoryCount, HistoryOffset                      int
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
	// A lone checklist sits directly between the dividers, even with one task.
	divider := Variant(usageRow >= 0, 1, 0)
	room := bottom - divider - historyStart - 9 - min(1, len(context.History))
	pluginTotal := 0
	for _, card := range context.Plugins {
		if actions := InteractiveRows(card, context.PluginActions); len(actions) > 0 {
			pluginTotal += len(actions)
			if len(context.Plugins) != 1 || !checklist(actions) {
				pluginTotal++
			}
		} else {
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
		HistoryStart: historyStart, HistoryCount: historyCount,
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
	padding := start - Variant(ctx.OnLeft, 0, 1) // The divider is added after layout.
	v := sidebarView{ctx: ctx, theme: theme, layout: SidebarGeometry(height, ctx), inner: inner, width: width, height: height, padding: padding, rows: make([]string, 0, height)}
	v.project()
	v.history()
	v.open(sessions)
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
		line := sidebarHistoryRow(v.ctx.History[i], contentWidth, depth, status, v.ctx.Frame)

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
	if v.layout.NewRow != len(v.rows) {
		v.rows = append(v.rows, v.cell(""))
	}
	v.rows = append(v.rows, v.cell(sidebarNewRow(v.inner, v.ctx.NewHover, v.theme)), v.cell(""))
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

func (v *sidebarView) plugins() {
	l := v.layout
	if l.PluginCount == 0 {
		return
	}
	v.padTo(l.PluginRow)
	v.rows = append(v.rows, v.separator())
	width, scroll := v.listWidth(l.PluginTotal, l.PluginCount)
	row := -l.PluginOffset
	add := func(line string) {
		if row >= 0 && row < l.PluginCount {
			if scroll {
				line = sidebarListScroll(line, width, row, l.PluginOffset, l.PluginCount, l.PluginTotal)
			}
			v.rows = append(v.rows, v.cell(line))
		}
		row++
	}
	for _, card := range v.ctx.Plugins {
		actions := InteractiveRows(card, v.ctx.PluginActions)
		list := checklist(actions)
		if len(v.ctx.Plugins) != 1 || !list {
			add(paint(fit(oneLine(card.Title), width), v.theme.Accent))
		}
		// Inset only the checklist content. Keep the full row interactive
		// and drop the inset before clipping a wide character and ellipsis.
		indent := ""
		if (list || card.Checklist) && width > 5 {
			indent = " "
		}
		bodyWidth := width - len(indent)
		if len(actions) > 0 {
			for _, a := range actions {
				if row < 0 || row >= l.PluginCount {
					row++
					continue
				}
				lines, btn := pluginActionRows(card.ID, a, bodyWidth, v.theme, true)
				line := indent + at(lines, 0)
				if btn.Width > 0 {
					btn.Width += len(indent)
					btn.Y = l.PluginStart + row
					hover := a.Checked != nil && btn.Contains(v.ctx.PluginHoverX, v.ctx.PluginHoverY)
					if hover {
						line = btn.HoverRow(line, v.ctx.PluginHoverX, v.theme)
					}
					v.buttons = btn.AppendTargets(v.buttons, hover)
				}
				add(line)
			}
		} else {
			for line := range strings.SplitSeq(PluginInline(card.Text, card.Spans, v.theme), "\n") {
				add(indent + fit(line, bodyWidth))
			}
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

// TodoRows is the list budget, excluding the single-line header.
const TodoRows = 5

func TodoComplete(plan []view.PlanStep) bool {
	return len(plan) > 0 && !slices.ContainsFunc(plan, func(step view.PlanStep) bool { return step.Status != "completed" })
}

// TodoTitle is "› n/total goal" collapsed and "⌄ n/total"
// expanded. n is the 1-based position of the first step in progress, or the
// completed count when none runs; only a collapsed title names that step.
// A finished plan keeps its disclosure arrow and adds a check after the count.
func TodoTitle(plan []view.PlanStep, theme config.Theme, width int, expanded bool) string {
	if len(plan) == 0 {
		return ""
	}
	done, current := 0, -1
	for i, step := range plan {
		switch step.Status {
		case "completed":
			done++
		case "in_progress":
			if current < 0 {
				current = i
			}
		}
	}
	mark := paint(Variant(expanded, "⌄", "›"), visualDim(theme))
	n := done
	if current >= 0 {
		n = current + 1
	}
	title := mark + " " + paint(fmt.Sprintf("%d/%d", n, len(plan)), theme.Accent)
	if !expanded && done == len(plan) {
		title += " " + paint("✓", theme.Success)
	}
	if !expanded && current >= 0 {
		if goal := oneLine(plan[current].Goal); goal != "" {
			title += " " + paint(goal, theme.Muted)
		}
	}
	return fit(title, width)
}

// TodoRow clips before animating so the sweep crosses the visible numbered
// text, never the marker or scroll gutter.
func TodoRow(plan []view.PlanStep, theme config.Theme, frame, width, offset, visible, row int) string {
	i := offset + row
	scroll := len(plan) > visible && width > 2
	if scroll {
		width -= 2
	}
	text := fit(fmt.Sprintf("%d. %s", i+1, oneLine(plan[i].Goal)), width-2)
	mark := paint("○", visualDim(theme))
	switch plan[i].Status {
	case "completed":
		mark = paint("✓", theme.Success)
		text = paint(text, theme.Muted)
	case "in_progress":
		text = animateTodoText(text, frame)
	default:
		text = paint(text, visualDim(theme))
	}
	line := fit(mark+" "+text, width)
	if scroll {
		return sidebarListScroll(line, width, row, offset, visible, len(plan))
	}
	return line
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
			name = ansi.Truncate(name, room-1, "…")
		} else {
			name = ""
		}
		w := 3
		if name != "" {
			w += 1 + ansi.StringWidth(name)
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
// SidebarFooterGeometry(inner, ctx.Usage, ctx.DaemonName). The daemon dot is
// green while connected and uses the error color otherwise.
func SidebarFooterLine(ctx SidebarContext, inner int, t config.Theme) string {
	c, name := footerLayout(inner, ctx.Usage, ctx.UsageMore, ctx.DaemonName)
	if inner <= 0 {
		return ""
	}
	cells := make([]string, 0, 4)
	at := 0
	place := func(r FooterRange, s string) {
		if r.Empty() {
			return
		}
		cells = append(cells, strings.Repeat(" ", r.Start-at), s)
		at = r.Start + ansi.StringWidth(ansi.Strip(s))
	}
	dot := Variant(ctx.Connected, t.Success, t.Error)
	daemon := paint(footerDaemonDot, dot)
	if c.Daemon.End-c.Daemon.Start >= 3 {
		if name != "" {
			daemon += " " + paint(name, t.Text)
		}
		daemon += " " + paint(footerDaemonArrow, t.Muted)
	}
	place(c.Daemon, daemon)
	if !c.Usage.Empty() {
		s := PlanUsageLine(ctx.Usage, c.Usage.End-c.Usage.Start, t)
		if len(ctx.Usage) == 0 {
			s = paint(footerMore, t.Muted)
		}
		if s != "" {
			w := ansi.StringWidth(s)
			place(FooterRange{c.Usage.End - w, c.Usage.End}, s)
		}
	}
	cells = append(cells, strings.Repeat(" ", max(0, inner-at)))
	return strings.Join(cells, "")
}
