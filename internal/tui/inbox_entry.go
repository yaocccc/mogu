package tui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/tui/inbox"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// Bind Inbox to the existing searchable picker and sidebar activation path.
func (m *Model) openInbox() tea.Cmd {
	p := newPopup(kindList, m.tr("Inbox", "收件箱"))
	p.tag, p.hasEdit, p.filter = "inbox", true, true
	p.choose = func(m *Model, o option) tea.Cmd {
		s := m.sideChoices()
		if i := slices.Index(s.open, o.data.(*tab)); i >= 0 {
			return m.selectActive(s, i)
		}
		return nil
	}
	m.push(p)
	return nil
}

func (m *Model) syncInbox(p *popup) {
	selected, _ := p.chosen()
	s := m.sideChoices()
	rows := inbox.List(m.sessionRows(s, render.SidebarLayout{}), m.opts.Theme.Language)
	p.options = make([]option, len(rows))
	for i, row := range rows {
		p.options[i] = option{label: row.Label, detail: row.Detail, meta: row.Meta, data: s.open[row.Index]}
	}
	// Follow the same card through priority changes, even with a filter.
	for i, index := range p.visible() {
		if p.options[index].data == selected.data {
			p.selected = i
			break
		}
	}
}
