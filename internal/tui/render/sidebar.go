package render

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
)

// SessionRow is one line of the model's flattened, scrollable list.
type SessionRow struct {
	Kind                             string // "" (session), "heading", "project", "pager", "spacer", or "notice"
	Name, Short, Status              string
	Host, Project, Age               string
	ChildInput                       bool
	Selected, Hovered, Indented      bool
	Expanded, Grouping, Add, Actions bool
	HostHeading                      bool
	Pager, Hover                     HistoryAction
	Busy, Quiet                      bool
}

// HistoryPreview is the collapsed session window supplied by the controller.
const HistoryPreview = 5

type SidebarContext struct {
	Usage []PlanQuota // built-in quota meters; see UsageMore for a details-only footer
	// UsageMore marks hover-only detail rows: without meters the footer shows
	// a neutral "…" entry instead of a blank middle.
	UsageMore                bool
	Connected                bool
	DaemonName               string
	DaemonHover, ResumeHover bool
	NewKey                   string
	Draft                    bool
	RowCount, HistoryOffset  int // includes headings, notices and pagers
	Frame                    int // Shared working-message animation frame.
	SettingsHover            bool
	NewHover                 bool
	NewSelected              bool
	FocusRow                 int // Absolute row plus one; zero for none.
}

type SidebarLayout struct {
	navPadding, footerRule                                  bool
	DaemonRow, NewRow, UsageRow                             int // -1 when hidden
	HistoryStart, HistoryCount, HistoryOffset, HistoryTotal int
}

func SidebarGeometry(height int, context SidebarContext) SidebarLayout {
	end := max(0, height)
	l := SidebarLayout{DaemonRow: -1, NewRow: -1, UsageRow: -1}
	if end >= 5 {
		end--
		l.UsageRow = end
	}
	// Drop padding before sacrificing the preview on short terminals.
	l.navPadding = end >= 2+2+HistoryPreview
	if end > 0 {
		l.DaemonRow = 0
	}
	if end > 1 {
		l.NewRow = 1 + Variant(l.navPadding, 1, 0)
	}
	l.HistoryStart = min(end, 2+Variant(l.navPadding, 2, 0))
	l.HistoryTotal = max(0, context.RowCount)

	room := end - l.HistoryStart
	if room > HistoryPreview && l.HistoryTotal >= room {
		end--
		l.footerRule = true
	}
	l.HistoryCount = min(l.HistoryTotal, end-l.HistoryStart)
	l.HistoryOffset = min(max(0, context.HistoryOffset), l.HistoryTotal-l.HistoryCount)
	return l
}

// Include the padding above and below New session in its hit area.
func (l SidebarLayout) NewHit(y int) bool {
	if l.NewRow < 0 {
		return false
	}
	return y == l.NewRow || l.navPadding && (y == l.NewRow-1 || y == l.NewRow+1)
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

func (v *sidebarView) sidebarScrollMark(y, row, offset, visible, total int) string {
	start, thumb := ScrollThumb(total, visible, offset)
	// Preserve the frame's exact color at this screen row, including gradients.
	mark := v.divider[y]
	if row >= start && row < start+thumb {
		return strings.Replace(mark, "│", "┃", 1)
	}
	return mark
}

// SidebarRows lays out the sidebar rows.
func SidebarRows(sessions []SessionRow, theme config.Theme, width, height int, ctx SidebarContext) []string {
	if width <= 0 || height <= 0 {
		return nil
	}
	ctx.RowCount = len(sessions)
	start, inner := SidebarContentBounds(width)
	v := sidebarView{ctx: ctx, theme: theme, colors: sessionPalette(theme), layout: SidebarGeometry(height, ctx), inner: inner, width: width, height: height, padding: start, rows: make([]string, 0, height)}
	v.divider = sidebarDividerLines(height, theme)
	v.rows = append(v.rows, v.cell(sidebarDaemonLine(ctx, inner, theme)))
	v.nav(v.layout.NewRow, ctx.NewKey, ctx.NewSelected, ctx.NewHover)
	v.history(sessions)
	return v.finish()
}

type sidebarView struct {
	ctx                           SidebarContext
	theme                         config.Theme
	colors                        sessionColors
	layout                        SidebarLayout
	inner, width, height, padding int
	rows, divider                 []string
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
	line := navRow(room, selected, hover, v.theme, v.ctx.Draft)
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
		case "spacer":
			// Leave the content cells empty.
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
