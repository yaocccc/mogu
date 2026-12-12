package render

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"

	"github.com/charmbracelet/x/ansi"
)

// SidebarSessionRows is the number of terminal rows occupied by a session card.
const SidebarSessionRows = 1

// SidebarSessionCapacity reports how many complete cards fit in the sidebar.
func SidebarSessionCapacity(height int, contexts ...SidebarContext) int {
	var context SidebarContext
	if len(contexts) > 0 {
		context = contexts[0]
	}
	context.OpenCount = 10 // Measure the viewport without limiting it to existing tabs.
	return SidebarGeometry(height, context).OpenCount
}

const (
	workbenchText  = "200;200;204"
	workbenchMuted = "153;158;163"
)

func workbenchAccent(theme config.Theme) string {
	r, g, b, _ := lipgloss.Color(theme.Accent).RGBA()
	return fmt.Sprintf("%d;%d;%d", r>>8, g>>8, b>>8)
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

const cardBackground = "\x1b[48;2;57;64;66m"

// rowHighlight paints the card background across a full row. Unlike
// cardHighlight it survives SGR resets inside the line, so styled text keeps
// its own foreground while the background spans the row.
func rowHighlight(line string, width int) string {
	return backgroundRow(line, width, cardBackground)
}

// SidebarHoverRow keeps the row's foreground colors while highlighting it.
func SidebarHoverRow(line string, width int) string {
	return rowHighlight(line, width)
}

// ActiveSessionRow gives a popup selection the same gutter and continuous
// background as a selected session, even when its content resets styles.
func ActiveSessionRow(line string, width int, theme config.Theme) string {
	gutter, _ := cardGutter(width, true, workbenchAccent(theme))
	return rowHighlight(gutter+line, width)
}

// backgroundRow paints bg (an SGR background sequence) across a full row.
func backgroundRow(line string, width int, bg string) string {
	var out strings.Builder
	out.WriteString(bg)
	var state byte
	for rest := line; len(rest) > 0; {
		seq, _, n, next := ansi.DecodeSequence(rest, state, nil)
		rest, state = rest[n:], next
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
func cardHighlight(line string, width int, selected, hovered bool) string {
	if !selected && !hovered {
		return line
	}
	return cardBackground + line + strings.Repeat(" ", max(0, width-ansi.StringWidth(line))) + "\x1b[49m"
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
	heading := gutter + workbenchStyle(name, workbenchText, active)
	if moreWidth > 0 {
		color := workbenchMuted
		if moreHovered {
			color = workbenchAccent(theme)
		}
		heading += strings.Repeat(" ", width-moreWidth-1-ansi.StringWidth(heading)) + workbenchStyle(projectMoreLabel, color, false) + " "
	}
	return []string{
		cardHighlight(heading, width, active, hovered || focused),
		cardHighlight(gutter+workbenchStyle(path, workbenchMuted, active), width, active, hovered || focused),
	}
}

// ScrollbarMark shares the muted palette between RECENTS and the transcript.
func ScrollbarMark(mark string) string { return workbenchStyle(mark, workbenchMuted, false) }

// SessionSectionTitle and NewSessionLabel use the workbench palette.
func SessionSectionTitle(langs ...i18n.Language) string {
	return workbenchStyle(optionalLanguage(langs).Text("SESSIONS", "会话"), workbenchText, true)
}
func NewSessionLabel(theme config.Theme) string {
	return workbenchStyle("+", workbenchAccent(theme), false) + " " + workbenchStyle(tr(theme, "New session", "新会话"), workbenchMuted, false)
}

// Actions on the New session row.
const (
	SidebarNewChat = "chat"
	SidebarNewMore = "more"
)

// The New session row reveals the project list's "⋯" only while the pointer
// is near its end; clicking it opens a menu drawn by the caller. Below this
// width the whole row is the chat action.
const (
	sidebarNewMoreCells    = 4
	sidebarNewActionsWidth = 10
)

// sidebarMoreStart is the first content column of the "⋯" hit area.
func sidebarMoreStart(width int) int {
	width = max(0, width)
	if width < sidebarNewActionsWidth {
		return width
	}
	return width - sidebarNewMoreCells
}

// SidebarNewHit maps a 0-based column within the content width to the action
// there on the New session row: "chat", "more" (the trailing cells around ⋯)
// or "". The hit areas are fixed cells, so the optional language (matching
// the other sidebar layout helpers) does not move them.
func SidebarNewHit(width, column int, _ ...i18n.Language) string {
	if column < 0 || column >= width {
		return ""
	}
	if column >= sidebarMoreStart(width) {
		return SidebarNewMore
	}
	return SidebarNewChat
}

// sidebarNewRow draws the New session row at exactly the content width. Hover
// never changes colors or backgrounds; it only reveals ⋯ when hover is "more".
func sidebarNewRow(width int, hover string, theme config.Theme) string {
	if width <= 0 {
		return ""
	}
	start := sidebarMoreStart(width)
	labelWidth := start
	if start < width {
		labelWidth-- // Keep one space between the label and the ⋯ area.
	}
	line := fit(NewSessionLabel(theme), labelWidth)
	line += strings.Repeat(" ", max(0, start-ansi.StringWidth(line)))
	if start < width && hover == SidebarNewMore {
		line += strings.Repeat(" ", width-start-ansi.StringWidth(projectMoreLabel)) + workbenchStyle(projectMoreLabel, workbenchMuted, false)
	}
	return line + strings.Repeat(" ", max(0, width-ansi.StringWidth(line)))
}

// Status never shifts a history title.
func sidebarHistoryRow(name string, width, depth int, status string, frame int) string {
	prefix := ThreadPrefix(depth)
	indent := strings.Repeat(" ", min(2, max(0, width)))
	line := fit(prefix+oneLine(name), max(0, width-len(indent)))
	if status == "input" && width >= 4 {
		_, color := sessionMarker(status, "")
		indent = workbenchStyle("?", color, false) + " "
	}
	if status == "working" && strings.HasPrefix(line, prefix) {
		return indent + workbenchStyle(prefix, workbenchText, false) + workingTitle(line[len(prefix):], frame)
	}
	return indent + workbenchStyle(line, workbenchText, false)
}

// Move a narrow dim band across the normal title. Step by cells,
// but style whole graphemes so wide characters and emoji stay intact.
func workingTitle(title string, frame int) string {
	const period, active = 26, 19 // 80ms ticks, with a short pause at normal brightness
	phase := frame % period
	if phase >= active {
		return workbenchStyle(title, workbenchText, false)
	}
	center := phase*(ansi.StringWidth(title)+2)/(active-1) - 1
	var out strings.Builder
	var state byte
	cell := 0
	for len(title) > 0 {
		ch, w, n, next := ansi.DecodeSequence(title, state, nil)
		color := workbenchText
		switch {
		case cell <= center+1 && cell+w > center-1:
			color = workbenchMuted
		case cell <= center+2 && cell+w > center-2:
			color = "177;179;184" // halfway between muted and normal
		}
		out.WriteString(workbenchStyle(ch, color, false))
		cell, title, state = cell+w, title[n:], next
	}
	return out.String()
}

func sessionMarker(state, accent string) (mark, color string) {
	switch state {
	case "", "idle":
		return "○", workbenchMuted
	case ">_", "working", "running":
		return "●", accent
	case "blocked", "input", "ask", "waiting":
		return "●", "221;190;112"
	case "done":
		return "●", "113;181;166"
	case "error", "fail":
		return "●", "218;126;126"
	default:
		return "●", workbenchMuted
	}
}

func sessionCloseLabel(lang i18n.Language) string { return lang.Text("Close", "关闭") }

// ActiveSessionCloseStart returns the first cell of the hover action, or -1.
// Pass the theme's language: the label width differs between languages.
func ActiveSessionCloseStart(width int, langs ...i18n.Language) int {
	if width < 10 {
		return -1
	}
	return width - ansi.StringWidth(sessionCloseLabel(optionalLanguage(langs)))
}

func sidebarSessionCards(sessions []SessionRow, width, height int, accent string, lang i18n.Language) []string {
	if width <= 0 || height < SidebarSessionRows {
		return nil
	}
	count := min(len(sessions), height/SidebarSessionRows)
	rows := make([]string, 0, count*SidebarSessionRows)
	for _, s := range sessions[:count] {
		line, used := cardGutter(width, s.Selected, accent)
		room := width - used
		closeAt := ActiveSessionCloseStart(width, lang)
		showClose := s.Hovered && closeAt >= 0
		if showClose {
			room = closeAt - used - 1
		}
		state, unread, _ := strings.Cut(oneLine(s.Status), " ")
		mark, color := sessionMarker(state, accent)
		if room > 0 {
			line += workbenchStyle(mark, color, false)
			room--
		}
		if room > 0 {
			line += " "
			room--
		}
		if unread != "" && ansi.StringWidth(unread)+2 <= room {
			room -= ansi.StringWidth(unread) + 1
		} else {
			unread = ""
		}
		// Leave at least half of the remaining space for the title.
		if w := (room - 1) / 2; w >= 3 && s.Project != "" {
			project := fit(oneLine(s.Project), w)
			line += workbenchStyle(project, workbenchMuted, false) + " "
			room -= ansi.StringWidth(project) + 1
		}
		line += workbenchStyle(fit(oneLine(s.Name), room), workbenchText, false)
		if unread != "" {
			line += " " + workbenchStyle(unread, color, false)
		}
		if showClose {
			line += strings.Repeat(" ", closeAt-ansi.StringWidth(line)) + workbenchStyle(sessionCloseLabel(lang), workbenchMuted, false)
		}
		rows = append(rows, cardHighlight(line, width, s.Selected, s.Hovered))
	}
	return rows
}

// ThreadPrefix is deliberately bounded, not a precise tree diagram.
// Ported from pi-goui internal/core/session/threads.go.
func ThreadPrefix(depth int) string {
	if depth <= 0 {
		return ""
	}
	return strings.Repeat("  ", min(depth-1, 3)) + "↳ "
}
