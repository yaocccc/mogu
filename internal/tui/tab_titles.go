package tui

import (
	tea "charm.land/bubbletea/v2"

	"github.com/yaocccc/mogu/internal/proto"
)

// Recent rows are project-scoped. Hydrate only the other open tabs that
// have neither an explicit name nor a usable live title, without opening them.
func (m *Model) requestTabTitles() tea.Cmd {
	if !m.logical || m.conn == nil {
		return nil
	}
	known := map[string]string{}
	for _, row := range m.recent {
		known[row.LogicalID] = summaryText(row)
	}
	var cmds []tea.Cmd
	var ids []string
	tabs := map[string]int{}
	flush := func() {
		if len(ids) == 0 {
			return
		}
		cmds = append(cmds, m.call(request{method: proto.MethodSessionsList, version: m.historyVersion, titleTabs: tabs}, proto.SessionsListParams{LogicalIDs: ids, Indexed: true}))
		ids, tabs = nil, map[string]int{}
	}
	for _, t := range m.tabs {
		id := t.logicalID
		if id == "" || m.hidden[id] || t.meta().Hidden {
			continue
		}
		if name := known[id]; name != "" {
			t.listTitle = name
			continue
		}
		if m.openTitle(t) != "" {
			continue
		}
		ids = append(ids, id)
		tabs[id] = t.id
		if len(ids) == 200 {
			flush()
		}
	}
	flush()
	return tea.Batch(cmds...)
}

func (m *Model) acceptTabTitles(r request, rows []proto.SessionSummary) {
	if r.version != m.historyVersion {
		return
	}
	for _, row := range rows {
		id, ok := r.titleTabs[row.LogicalID]
		if !ok || m.hidden[row.LogicalID] {
			continue
		}
		if t := m.byID(id); t != nil && t.logicalID == row.LogicalID && !t.meta().Hidden {
			if text := summaryText(row); text != "" {
				t.listTitle = text
			}
		}
	}
}
