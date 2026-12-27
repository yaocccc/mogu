package render

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/threads"
)

const (
	workbenchText  = "200;200;204"
	workbenchMuted = "153;158;163"
)

func workbenchAccent(theme config.Theme) string { return workbenchColor(theme.Accent) }

// Convert once per sidebar, not per row or animated grapheme.
type sessionColors struct {
	text, muted, midpoint, accent, warning, success, dim string
}

func sessionPalette(theme config.Theme) sessionColors {
	tc, mc := colorRGBA(theme.Text), colorRGBA(theme.Muted)
	mid := func(a, b uint32) uint32 { return ((a >> 8) + (b >> 8) + 1) / 2 }
	return sessionColors{
		text: workbenchColor(theme.Text), muted: workbenchColor(theme.Muted),
		midpoint: fmt.Sprintf("%d;%d;%d", mid(tc[0], mc[0]), mid(tc[1], mc[1]), mid(tc[2], mc[2])),
		accent:   workbenchAccent(theme), warning: workbenchColor(theme.Warning),
		success: workbenchColor(theme.Success), dim: workbenchColor(visualDim(theme)),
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
		marker = workbenchStyle("▎"+marker[1:], accent, false)
	}
	return marker, size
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

func (c sessionColors) sessionRow(row SessionRow, width, shortCol, frame int) string {
	if width <= 0 {
		return ""
	}
	right := ""
	switch row.Status {
	case "working":
		right = workbenchStyle(loadingGlyph, c.accent, false)
	case "input":
		right = workbenchStyle("●", c.warning, false)
	default:
		if row.Status == "done" {
			right = workbenchStyle("✓", c.success, false)
		}
		if age := oneLine(row.Age); age != "" && width >= 7+shortCol+ansi.StringWidth(age) {
			if right != "" {
				right += " "
			}
			right += workbenchStyle(age, c.dim, false)
		}
	}

	room := width
	if right != "" {
		// Leave one cell of right padding inside the content area.
		if width > 2 {
			right += " "
		}
		room = max(0, width-ansi.StringWidth(right)-1)
	}
	line, gutter := cardGutter(max(0, room-shortCol-2), row.Selected, c.accent)
	room -= gutter
	if row.Indented && shortCol == 0 && room >= 5 {
		shortCol = 1
	}
	if shortCol > 0 && room > shortCol {
		short := fit(oneLine(row.Short), shortCol)
		line += workbenchStyle(short, c.muted, false) + strings.Repeat(" ", shortCol+1-ansi.StringWidth(short))
		room -= shortCol + 1
	}
	if branch := threads.Prefix(row.Depth); branch != "" && room > ansi.StringWidth(branch) {
		line += workbenchStyle(branch, c.muted, false)
		room -= ansi.StringWidth(branch)
	}

	title := oneLine(row.Name)
	// Keep space for the title and share the remaining prefix between labels.
	budget := max(room/2, room-ansi.StringWidth(title))
	parts := []string{oneLine(row.Host), oneLine(row.Project), oneLine(row.Checkout)}
	needed := 0
	for _, part := range parts {
		if part != "" {
			needed += ansi.StringWidth(part) + 1
		}
	}
	for i, part := range parts {
		if part == "" {
			continue
		}
		limit := budget
		cells := ansi.StringWidth(part) + 1
		if needed > budget && needed > cells {
			limit /= 2
		}
		needed -= cells
		if label := fit(part, limit-1); label != "" {
			label += Variant(i == 0, " ", "/")
			line += workbenchStyle(label, c.muted, false)
			cells := ansi.StringWidth(label)
			room -= cells
			budget -= cells
		}
	}
	title = fit(title, room)
	if row.Status == "working" {
		line += c.workingTitle(title, frame)
	} else {
		line += workbenchStyle(title, c.text, row.Selected)
	}
	if right != "" {
		line += strings.Repeat(" ", max(0, width-ansi.StringWidth(line)-ansi.StringWidth(right))) + right
	}
	return line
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
