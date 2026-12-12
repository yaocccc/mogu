package tui

import (
	"slices"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// Leave room for a model and Fastmode before adding the tab separator.
func (m *Model) filterChrome(t *tab) int {
	if len(m.backendFilters(t)) == 0 {
		return 0
	}
	if m.lay.model.y <= footerFixedRows(2)+footerExtraRows {
		return 1
	}
	return 2
}

func (m *Model) cycleBackend(t *tab, dir int) {
	filters := m.backendFilters(t)
	if len(filters) == 0 || t.footer.setting {
		return
	}
	i := slices.IndexFunc(filters, func(b backendFilter) bool { return b.id == t.footer.backend })
	m.filterBackend(t, filters[(i+dir+len(filters))%len(filters)].id)
}
func (m *Model) filterBackend(t *tab, id string) {
	t.footer.backend, t.footer.backendReady, t.footer.menu = id, true, 0
	m.focusFooterModel(t)
}

type backendTab struct {
	backendFilter
	x, width int
}

// Drawing and hit testing share the padded tab cells, excluding the count.
func (m *Model) backendTabs(t *tab, width int) []backendTab {
	filters := m.backendFilters(t)
	if len(filters) == 0 || width < 3 {
		return nil
	}
	active := 0
	for i, f := range filters {
		if f.id == t.footer.backend {
			active = i
		}
	}
	// In a narrow panel scroll whole tabs, keeping the active one visible.
	start := active
	free := width - ansi.StringWidth(filters[active].label) - 2
	for start > 0 && free >= ansi.StringWidth(filters[start-1].label)+3 {
		start--
		free -= ansi.StringWidth(filters[start].label) + 3
	}
	var tabs []backendTab
	pos := 0
	for _, f := range filters[start:] {
		f.label = ansi.Truncate(f.label, width-2, "…")
		w := ansi.StringWidth(f.label) + 2
		if pos+w > width {
			break
		}
		tabs = append(tabs, backendTab{backendFilter: f, x: pos, width: w})
		pos += w + 1
	}
	return tabs
}

func (m *Model) paintBackendTabs(t *tab, frame []string, width, count, hover int) {
	th := m.opts.Theme
	selected := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(th.Background)).Background(lipgloss.Color(th.Accent))
	var row strings.Builder
	for _, b := range m.backendTabs(t, width-2*footerInset) {
		if b.x > 0 {
			row.WriteByte(' ')
		}
		label := " " + b.label + " "
		switch {
		case b.id == t.footer.backend:
			row.WriteString(selected.Render(label))
		case hover >= b.x && hover < b.x+b.width:
			row.WriteString(paint(label, th.Text))
		default:
			row.WriteString(paint(label, th.Muted))
		}
	}
	total := strconv.Itoa(count) + " model"
	if count != 1 {
		total += "s"
	}
	if gap := width - 2*footerInset - ansi.StringWidth(row.String()) - len(total); gap >= 2 {
		row.WriteString(strings.Repeat(" ", gap) + paint(total, th.Dim))
	}
	footerFrameRow(frame, 1, width, row.String())
}

// Paint the inner cells after framing so that frame text styles don't
// override muted source labels or the currently selected route.
func footerFrameRow(frame []string, row, width int, s string) {
	inner := width - 2*footerInset
	frame[row] = ansi.Cut(frame[row], 0, footerInset) + clip(s, inner) + ansi.Cut(frame[row], width-footerInset, width)
}
func (m *Model) paintRouteRows(frame []string, opts []footerOption, width, header, start, count, cursor int) {
	th := m.opts.Theme
	rowWidth := width - 2*footerInset
	indent := ""
	if len(opts) > 0 && opts[0].heading {
		indent = " "
	}
	for i := start; i < min(len(opts), start+count); i++ {
		o := opts[i]
		row := 1 + header + i - start
		if o.heading {
			footerFrameRow(frame, row, width, bold(o.label, th.Muted))
			continue
		}
		color := th.Text
		if o.disabled {
			color = th.Muted
		}
		// The cursor follows navigation; the check stays on the chosen model.
		tail := strings.Repeat(" ", min(2, max(0, rowWidth-len(indent)-5)))
		if o.selected {
			tail = paint(" ✓", th.Accent) + tail
		}
		space := rowWidth - 2 - len(indent) - ansi.StringWidth(tail)
		label := o.label
		detail := ""
		if o.detail != "" && space >= 5 {
			label = ansi.Truncate(label, space-2-min(space/2, ansi.StringWidth(o.detail)), "…")
			detail = "  " + paint(ansi.Truncate(o.detail, space-ansi.StringWidth(label)-2, "…"), th.Muted)
		}
		content := indent + clip(paint(label, color)+detail, space) + tail
		s := "  " + content
		if i == cursor {
			s = render.ActiveSessionRow(content, rowWidth, th)
		}
		footerFrameRow(frame, row, width, s)
	}
}
