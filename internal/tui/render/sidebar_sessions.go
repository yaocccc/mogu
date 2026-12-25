package render

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/threads"

	"github.com/charmbracelet/x/ansi"
)

// SidebarSessionRows is the number of terminal rows occupied by a session card.
const SidebarSessionRows = 2

const (
	workbenchText  = "200;200;204"
	workbenchMuted = "153;158;163"
)

func workbenchAccent(theme config.Theme) string { return workbenchColor(theme.Accent) }

// Convert once per sidebar, not per row or animated grapheme.
type sessionColors struct {
	text, muted, midpoint, accent, warning, success, failure string
}

func sessionPalette(theme config.Theme) sessionColors {
	tc, mc := colorRGBA(theme.Text), colorRGBA(theme.Muted)
	mid := func(a, b uint32) uint32 { return ((a >> 8) + (b >> 8) + 1) / 2 }
	return sessionColors{
		text: workbenchColor(theme.Text), muted: workbenchColor(theme.Muted),
		midpoint: fmt.Sprintf("%d;%d;%d", mid(tc[0], mc[0]), mid(tc[1], mc[1]), mid(tc[2], mc[2])),
		accent:   workbenchAccent(theme), warning: workbenchColor(theme.Warning),
		success: workbenchColor(theme.Success), failure: workbenchColor(theme.Error),
	}
}

func workbenchColor(color string) string {
	c := colorRGBA(color)
	return fmt.Sprintf("%d;%d;%d", c[0]>>8, c[1]>>8, c[2]>>8)
}

// workbenchStyle resets only the attributes it changes; never paint a background.
func workbenchStyle(text, color string, bold bool) string {
	if text == "" {
		return ""
	}
	start, end := "", ""
	if bold {
		start, end = "\x1b[1m", "\x1b[22m"
	}
	return start + "\x1b[38;2;" + color + "m" + text + "\x1b[39m" + end
}

// cardColor is shared by selected sessions, hover highlights and assistant code.
func cardColor(theme config.Theme) string {
	return cmp.Or(theme.CardBackground, config.DefaultCardBackground)
}

func cardBackground(theme config.Theme) string {
	return "\x1b[48;2;" + workbenchColor(cardColor(theme)) + "m"
}

// rowHighlight paints the card background across a full row. Unlike
// cardHighlight it survives SGR resets inside the line, so styled text keeps
// its own foreground while the background spans the row.
func rowHighlight(line string, width int, theme config.Theme) string {
	return backgroundRow(line, width, cardBackground(theme))
}

// SidebarHoverRow keeps the row's foreground colors while highlighting it.
func SidebarHoverRow(line string, width int, theme config.Theme) string {
	return rowHighlight(line, width, theme)
}

// ActiveSessionRow gives a popup selection the same gutter and continuous
// background as a selected session, even when its content resets styles.
func ActiveSessionRow(line string, width int, theme config.Theme) string {
	gutter, _ := cardGutter(width, true, workbenchAccent(theme))
	return rowHighlight(gutter+line, width, theme)
}

// backgroundRow paints bg (an SGR background sequence) across a full row.
func backgroundRow(line string, width int, bg string) string {
	var out strings.Builder
	out.WriteString(bg)
	for seq, _ := range sequences(line) {
		out.WriteString(seq)
		if sgrResetsBackground(seq) {
			out.WriteString(bg)
		}
	}
	out.WriteString(strings.Repeat(" ", max(0, width-ansi.StringWidth(line))))
	out.WriteString("\x1b[49m")
	return out.String()
}

// sgrResetsBackground reports an SGR sequence that clears the background:
// a full reset (empty or 0 parameter) or an explicit default background (49).
// Color arguments after 38/48/58 are skipped, not read as reset codes.
func sgrResetsBackground(seq string) bool {
	if !strings.HasPrefix(seq, "\x1b[") || !strings.HasSuffix(seq, "m") {
		return false
	}
	params := strings.Split(seq[2:len(seq)-1], ";")
	for i := 0; i < len(params); i++ {
		code, _, _ := strings.Cut(params[i], ":")
		switch code {
		case "", "0", "49":
			return true
		case "38", "48", "58":
			if strings.Contains(params[i], ":") || i+1 >= len(params) {
				continue
			}
			if params[i+1] == "5" {
				i += 2
			} else if params[i+1] == "2" {
				i += 4
			}
		}
	}
	return false
}

// Fill the full width of selected and hovered cards.
func cardHighlight(line string, width int, selected, hovered bool, theme config.Theme) string {
	if !selected && !hovered {
		return line
	}
	return cardBackground(theme) + line + strings.Repeat(" ", max(0, width-ansi.StringWidth(line))) + "\x1b[49m"
}

func cardGutter(width int, selected bool, accent string) (string, int) {
	size := min(2, max(0, width))
	marker := strings.Repeat(" ", size)
	if selected && size > 0 {
		marker = "▎" + marker[1:]
	}
	return workbenchStyle(marker, accent, false), size
}

const projectMoreLabel = "⋯"

func ProjectMoreWidth(width int, hovered bool) int {
	// Leave room for the menu gutter and its widest action (取消置顶).
	if labelWidth := ansi.StringWidth(projectMoreLabel); hovered && width >= 10 {
		return labelWidth
	}
	return 0
}

// ProjectCard renders the picker entry with the same highlights as session cards.
func ProjectCard(name, path string, width int, active, focused, hovered, moreHovered bool, theme config.Theme) []string {
	nameWidth := max(0, width-2)
	moreWidth := ProjectMoreWidth(width, hovered)
	if moreWidth > 0 {
		nameWidth -= moreWidth + 2
	}
	name = fit(oneLine(name), nameWidth)
	path = fit(oneLine(path), max(0, width-2))
	gutter, _ := cardGutter(width, active, workbenchAccent(theme))
	heading := gutter + workbenchStyle(name, workbenchColor(theme.Text), active)
	if moreWidth > 0 {
		color := workbenchColor(Variant(moreHovered, theme.Accent, theme.Muted))
		heading += strings.Repeat(" ", width-moreWidth-1-ansi.StringWidth(heading)) + workbenchStyle(projectMoreLabel, color, false) + " "
	}
	return []string{
		cardHighlight(heading, width, active, hovered || focused, theme),
		cardHighlight(gutter+workbenchStyle(path, workbenchColor(theme.Muted), active), width, active, hovered || focused, theme),
	}
}

// ScrollbarMark retains the transcript and popup scroll palette.
func ScrollbarMark(mark string) string { return workbenchStyle(mark, workbenchMuted, false) }

func navLabel(home, selected, hovered bool, theme config.Theme) string {
	label, icon := tr(theme, "New session", "新会话"), "+"
	if home {
		label, icon = tr(theme, "Home", "首页"), "⌂"
	}
	color := workbenchColor(theme.Text)
	accent := Variant(!home || selected || hovered, workbenchAccent(theme), color)
	return workbenchStyle(icon, accent, hovered) + " " + workbenchStyle(label, color, selected)
}

func navRow(width int, home, selected, hovered bool, theme config.Theme, draft bool) string {
	if width <= 0 {
		return ""
	}
	dot := ""
	if draft && width >= 4 {
		dot = " " + workbenchStyle("●", workbenchAccent(theme), false)
	}
	line := fit(navLabel(home, selected, hovered, theme), width-ansi.StringWidth(dot)) + dot
	return line + strings.Repeat(" ", max(0, width-ansi.StringWidth(line)))
}

// Status never shifts a history title.
func (c sessionColors) historyRow(name string, width int, meta SidebarHistoryMeta, frame int, shortCols ...int) string {
	prefix := threads.Prefix(meta.Depth)
	indent := strings.Repeat(" ", min(2, max(0, width)))
	room := width - len(indent)
	if meta.Status == "input" && width >= 4 {
		mark, color := c.sessionMarker(meta.Status)
		indent = workbenchStyle(mark, color, false) + " "
	}
	prefixWidth := ansi.StringWidth(prefix)
	if prefixWidth >= room {
		return indent + workbenchStyle(fit(prefix, room), c.text, false)
	}
	indent += workbenchStyle(prefix, c.text, false)
	room -= prefixWidth
	shortCol := at(shortCols, 0)
	if shortCol == 0 && meta.Short != "" {
		shortCol = min(3, ansi.StringWidth(oneLine(meta.Short)))
	}
	if shortCol > 0 && room >= shortCol+1+6 {
		short := fit(oneLine(meta.Short), shortCol)
		pad := max(0, shortCol-ansi.StringWidth(short)) + 1
		if short != "" {
			indent += workbenchStyle(short, c.muted, false)
		}
		indent += strings.Repeat(" ", pad)
		room -= shortCol + 1
	}
	if meta.Checkout != "" {
		// Reserve at least half the remaining row for the title.
		if label := fit(oneLine(meta.Checkout), room/2-1); label != "" {
			indent += workbenchStyle(label+"/", c.muted, false)
			room -= ansi.StringWidth(label) + 1
		}
	}
	title := fit(oneLine(name), room)
	if meta.Status == "working" {
		return indent + c.workingTitle(title, frame)
	}
	return indent + workbenchStyle(title, c.text, false)
}

// Move a narrow dim band across the normal title. Step by cells,
// but style whole graphemes so wide characters and emoji stay intact.
func (c sessionColors) workingTitle(title string, frame int) string {
	return sweepText(title, frame, c.text, c.muted, c.midpoint)
}

func sweepText(title string, frame int, base, band, midpoint string) string {
	center, active := sweepCenter(frame, ansi.StringWidth(title))
	if !active {
		return workbenchStyle(title, base, false)
	}
	var out strings.Builder
	cell := 0
	for ch, w := range sequences(title) {
		color := base
		switch {
		case cell <= center+1 && cell+w > center-1:
			color = band
		case cell <= center+2 && cell+w > center-2:
			color = midpoint
		}
		out.WriteString(workbenchStyle(ch, color, false))
		cell += w
	}
	return out.String()
}

func (c sessionColors) sessionMarker(state string) (mark, color string) {
	switch state {
	case "", "idle":
		return " ", c.muted
	case ">_", "working", "running":
		return " ", c.accent
	case "blocked", "input", "ask", "waiting":
		return "?", c.warning
	case "done":
		return "✓", c.success
	case "error", "fail":
		return "●", c.failure
	default:
		return "●", c.muted
	}
}

func sessionCloseLabel(lang i18n.Language) string { return lang.Text("Close", "关闭") }

// ActiveSessionRightPadding keeps the close action and elapsed time off the edge.
const ActiveSessionRightPadding = 1

// ActiveSessionCloseStart returns the first cell of the hover action, or -1.
// Pass the theme's language: the label width differs between languages.
func ActiveSessionCloseStart(width int, langs ...i18n.Language) int {
	if width < 10 {
		return -1
	}
	return width - ActiveSessionRightPadding - ansi.StringWidth(sessionCloseLabel(at(langs, 0)))
}

func (v *sidebarView) sessionCards(sessions []SessionRow, width, height int) []string {
	if width <= 0 || height < SidebarSessionRows {
		return nil
	}
	c, theme := v.colors, v.theme
	accent := c.accent
	dim := workbenchColor(visualDim(theme))
	count := min(len(sessions), height/SidebarSessionRows)
	rows := make([]string, 0, count*SidebarSessionRows)
	closeAt := ActiveSessionCloseStart(width, theme.Language)
	shortCol := 0
	for _, s := range sessions[:count] {
		if w := ansi.StringWidth(oneLine(s.Short)); w > shortCol {
			shortCol = min(3, w)
		}
	}
	for _, s := range sessions[:count] {
		state, unread, _ := strings.Cut(oneLine(s.Status), " ")
		mark, color := c.sessionMarker(state)
		marker := workbenchStyle(mark, color, false)
		if s.Selected && mark == " " {
			marker = workbenchStyle("▎", accent, false)
		}
		showClose := s.Hovered && closeAt >= 0
		room := Variant(showClose, closeAt-2, width-1)
		space := Variant(room > 0, " ", "")
		room -= len(space)
		suffix := ""
		if n := ansi.StringWidth(unread); unread != "" && n+2 <= room {
			suffix = " " + workbenchStyle(unread, color, false)
			room -= n + 1
		}
		shortCell := ""
		shortPad := 0
		if shortCol > 0 && room >= shortCol+1+6 {
			short := fit(oneLine(s.Short), shortCol)
			pad := max(0, shortCol-ansi.StringWidth(short)) + 1
			if short != "" {
				shortCell = workbenchStyle(short, c.muted, false)
			}
			shortCell += strings.Repeat(" ", pad)
			shortPad = shortCol + 1
			room -= shortPad
		}
		title := fit(oneLine(s.Name), room)
		switch state {
		case ">_", "working", "running":
			title = c.workingTitle(title, v.ctx.Frame)
		default:
			title = workbenchStyle(title, c.text, false)
		}
		line := marker + space + shortCell + title + suffix
		if showClose {
			line += strings.Repeat(" ", max(0, closeAt-ansi.StringWidth(line))) + workbenchStyle(sessionCloseLabel(theme.Language), c.muted, false)
		}
		rows = append(rows, cardHighlight(line, width, s.Selected, s.Hovered, theme))

		// Align the project under the title and the time under the close action.
		gutter, indent := cardGutter(width, s.Selected && mark != "?", accent)
		if shortPad > 0 && width-indent-shortPad >= 8 {
			gutter += strings.Repeat(" ", shortPad)
			indent += shortPad
		}
		room = width - indent
		elapsed := s.Elapsed
		if len(elapsed)+ActiveSessionRightPadding > room {
			elapsed = ""
		}
		if elapsed != "" {
			room -= len(elapsed) + ActiveSessionRightPadding + 1
		}
		detail := cardDetail(oneLine(s.Host), oneLine(s.Project), oneLine(s.Backend), room)
		if elapsed != "" {
			elapsed += strings.Repeat(" ", ActiveSessionRightPadding)
			detail += strings.Repeat(" ", max(0, width-indent-ansi.StringWidth(detail)-len(elapsed))) + elapsed
		}
		rows = append(rows, cardHighlight(gutter+workbenchStyle(detail, dim, false), width, s.Selected, s.Hovered, theme))
	}
	return rows
}

// cardDetail is "host · project · backend". The backend is kept whole while
// it fits; the host never takes more than half of the rest from the project.
func cardDetail(host, project, backend string, room int) string {
	const sep = " · "
	head := func(room int) string {
		if host == "" || project == "" {
			return fit(project+host, room)
		}
		avail := room - ansi.StringWidth(sep)
		pw := min(ansi.StringWidth(project), max((avail+1)/2, avail-ansi.StringWidth(host)))
		if avail-pw < 2 {
			return fit(project, room)
		}
		return fit(host, avail-pw) + sep + fit(project, pw)
	}
	if backend == "" {
		return head(room)
	}
	n := room - ansi.StringWidth(sep+backend)
	if host == "" && project == "" || n <= 0 {
		return fit(backend, room)
	}
	return head(n) + sep + backend
}
