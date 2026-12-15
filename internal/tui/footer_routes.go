package tui

import (
	"slices"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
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
	m.filterBackend(t, nextFilter(filters, t.footer.backend, dir))
}
func (m *Model) filterBackend(t *tab, id string) {
	t.footer.backend, t.footer.backendReady, t.footer.menu, t.footer.focus = id, true, 0, 0
	m.focusFooterModel(t)
	if saved := m.savedModelGroup(); saved == nil || *saved != id {
		m.saveModelGroup(id)
	}
}

// rememberInitialGroup saves the group shown when nothing is saved yet, so
// choosing a model or closing keeps it (All included) for the next open.
// A loading catalog or a single backend has no real group to remember.
func (m *Model) rememberInitialGroup(t *tab) {
	f := &t.footer
	if m.routes && f.pinned && f.backendReady && m.savedModelGroup() == nil && m.backendFilters(t) != nil {
		m.saveModelGroup(f.backend)
	}
}

func (m *Model) saveModelGroup(id string) {
	m.modelGroup = &id
	if err := config.SaveModelGroup(id); err != nil {
		m.warn(m.tr("Could not save model group", "模型分组偏好保存失败"))
	}
}

// savedModelGroup is the last backend group used in any tab.
func (m *Model) savedModelGroup() *string {
	if !m.modelGroupRead {
		m.modelGroup, _ = config.ModelGroup()
		m.modelGroupRead = true
	}
	return m.modelGroup
}

// initialGroup prefers the remembered group while it is still offered,
// then the selected route's backend.
func (m *Model) initialGroup(t *tab, rows []proto.ModelRoute) string {
	if g := m.savedModelGroup(); g != nil && (*g == "" || slices.ContainsFunc(rows, func(r proto.ModelRoute) bool { return r.BackendID == *g })) {
		return *g
	}
	selected, _ := m.selectedRoute(t)
	return selected.BackendID
}

type pickerFilter struct{ id, label string }

func nextFilter(filters []pickerFilter, active string, dir int) string {
	i := slices.IndexFunc(filters, func(b pickerFilter) bool { return b.id == active })
	return filters[(i+dir+len(filters))%len(filters)].id
}

type filterTab struct {
	pickerFilter
	x, width int
}

func (m *Model) backendTabs(t *tab, width int) []filterTab {
	return filterTabs(m.backendFilters(t), t.footer.backend, width)
}

// Model and session pickers share the padded cells for drawing and hit testing.
func filterTabs(filters []pickerFilter, selected string, width int) []filterTab {
	return groupedTabs(filters, selected, width, -1)
}

// split is the first tab after an optional non-interactive separator.
// Include its two extra cells only when both adjacent tabs are visible.
func groupedTabs(filters []pickerFilter, selected string, width, split int) []filterTab {
	if len(filters) == 0 || width < 3 {
		return nil
	}
	active := 0
	for i, f := range filters {
		if f.id == selected {
			active = i
		}
	}
	// In a narrow panel scroll whole tabs, keeping the active one visible.
	start := active
	free := width - ansi.StringWidth(filters[active].label) - 2
	for start > 0 {
		cost := ansi.StringWidth(filters[start-1].label) + 3
		if start == split {
			cost += 2
		}
		if free < cost {
			break
		}
		start--
		free -= cost
	}
	var tabs []filterTab
	pos := 0
	for i, f := range filters[start:] {
		if i > 0 && start+i == split {
			pos += 2
		}
		f.label = ansi.Truncate(f.label, width-2, "…")
		w := ansi.StringWidth(f.label) + 2
		if pos+w > width {
			break
		}
		tabs = append(tabs, filterTab{pickerFilter: f, x: pos, width: w})
		pos += w + 1
	}
	return tabs
}

func (m *Model) filterRow(tabs []filterTab, active string, hover int) string {
	th := m.opts.Theme
	selected := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(th.Background)).Background(lipgloss.Color(th.Accent))
	var row strings.Builder
	end := 0
	for _, b := range tabs {
		switch b.x - end {
		case 1:
			row.WriteByte(' ')
		case 3:
			row.WriteString(paint(" │ ", th.Border))
		}
		end = b.x + b.width
		label := b.label
		if b.width > 1 { // overflow arrows take one cell
			label = " " + label + " "
		}
		switch {
		case b.id == active:
			row.WriteString(selected.Render(label))
		case hover >= b.x && hover < b.x+b.width:
			row.WriteString(paint(label, th.Text))
		default:
			row.WriteString(paint(label, th.Muted))
		}
	}
	return row.String()
}

func (m *Model) paintBackendTabs(t *tab, frame []string, width, count, hover int) {
	row := m.filterRow(m.backendTabs(t, width-2*footerInset), t.footer.backend, hover)
	total := strconv.Itoa(count) + " model"
	if count != 1 {
		total += "s"
	}
	if gap := width - 2*footerInset - ansi.StringWidth(row) - len(total); gap >= 2 {
		row += strings.Repeat(" ", gap) + paint(total, m.opts.Theme.Dim)
	}
	footerFrameRow(frame, 1, width, row)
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
	indent := render.Variant(len(opts) > 0 && opts[0].heading, " ", "")
	for i := start; i < min(len(opts), start+count); i++ {
		o := opts[i]
		row := 1 + header + i - start
		if o.heading {
			footerFrameRow(frame, row, width, bold(o.label, th.Muted))
			continue
		}
		color := render.Variant(o.disabled, th.Muted, th.Text)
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
