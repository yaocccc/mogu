package tui

import (
	"cmp"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/sidebar"
	"github.com/yaocccc/mogu/internal/view"
)

// Read only the open summary's direct children. Keep the old list visible
// until the last page arrives; a concurrent change queues one more read.
func (m *Model) readSummaryTasks() tea.Cmd {
	s := m.currentSummary()
	if s == nil || s.owner.logicalID == "" || m.cur.isChild() || s.loading != nil || !s.tasksDirty {
		return nil
	}
	return m.startTaskPages(s, false)
}

func (m *Model) startTaskPages(s *summaryState, restarted bool) tea.Cmd {
	s.tasksDirty, s.taskRestarted = false, restarted
	s.loading = []proto.SessionSummary{}
	return m.taskPage(s, "")
}

func (m *Model) taskPage(s *summaryState, cursor string) tea.Cmd {
	r := s.owner
	r.method, r.cursor = proto.MethodSessionsList, cursor
	return m.call(r, proto.SessionsListParams{DelegatedBy: r.logicalID, OmitArchived: true, Indexed: true, Limit: 200, Cursor: cursor})
}

func (m *Model) taskReply(r request, msg client.Message) tea.Cmd {
	s := m.currentSummary()
	if s == nil || s.owner.pluginSeq != r.pluginSeq {
		return nil
	}
	// A delivery can change archived membership between pages. Keep the
	// displayed rows, discard the incomplete chain and restart only once.
	if r.cursor != "" && msg.Error != nil && msg.Error.Reason == "list_changed" && !s.taskRestarted {
		return m.startTaskPages(s, true)
	}
	page, err := decode[proto.SessionsListResult](msg.Result)
	s.taskError = err != nil || msg.Error != nil || page.Next != "" && page.Next == r.cursor
	if !s.taskError {
		for _, row := range page.Sessions {
			if row.DelegatedBy == r.logicalID && row.LogicalID != "" {
				s.loading = append(s.loading, row)
			}
		}
		if page.Next != "" {
			return m.taskPage(s, page.Next)
		}
		s.tasks = s.loading
	}
	s.loading = nil
	m.showSummary(s, s.cards)
	return m.readSummaryTasks()
}

func (m *Model) taskStatus(live proto.SessionInfo, result string) string {
	if live.Status == proto.StatusError || live.Phase == proto.PhaseFailed {
		return m.tr("Failed", "失败")
	}
	switch sidebar.RunningStatus(live) {
	case "input":
		return m.tr("Waiting", "待处理")
	case "working":
		return m.tr("Running", "进行中")
	}
	switch result {
	case "completed":
		return m.tr("Done", "已完成")
	case "failed":
		return m.tr("Failed", "失败")
	case "interrupted":
		return m.tr("Interrupted", "已中断")
	}
	return m.tr("Pending", "待定")
}

// Only the local top-level section owns navigation. A plugin block can
// never supply an action target, and idle is not a completion receipt.
func (m *Model) taskSection(s *summaryState) view.DisplayBlock {
	section := view.DisplayBlock{Kind: "section", Key: render.TaskSection, Label: m.tr("Subtasks", "子任务")}
	live := make(map[string]proto.SessionInfo)
	for _, r := range m.running {
		if r.DelegatedBy == s.owner.logicalID && r.LogicalID != "" {
			live[r.LogicalID] = r
		}
	}
	type task struct {
		id, title, label string
		delegatedAt      int64
	}
	tasks := make([]task, 0, len(s.tasks))
	add := func(id, indexName, title, result string, delegatedAt int64) {
		r := live[id]
		if r.IndexName != "" || indexName == "" {
			title = cmp.Or(liveTitle(r), title)
		}
		title = cmp.Or(title, m.tr("Untitled task", "未命名任务"))
		tasks = append(tasks, task{id, title, m.taskStatus(r, result), delegatedAt})
		delete(live, id)
	}
	for _, row := range s.tasks {
		add(row.LogicalID, row.IndexName, summaryText(row), row.LastDispatch, row.DelegatedAt)
	}
	for _, r := range live {
		if !r.Hidden || sidebar.RunningStatus(r) != "" {
			add(r.LogicalID, "", "", "", r.DelegatedAt)
		}
	}
	slices.SortFunc(tasks, func(a, b task) int {
		return cmp.Or(cmp.Compare(a.delegatedAt, b.delegatedAt), cmp.Compare(a.id, b.id))
	})
	for _, t := range tasks {
		section.Blocks = append(section.Blocks, view.DisplayBlock{
			Kind: "section", Key: t.id, Text: line(t.title), Label: t.label,
		})
	}
	return section
}

func (m *Model) openSummaryTask(id string) tea.Cmd {
	return m.openRecent(recentTarget{logicalID: id, delegatedBy: m.cur.logicalID})
}

func (t *tab) parentID() string {
	return cmp.Or(t.meta().DelegatedBy, t.delegatedBy)
}

func (m *Model) summaryControl(d *pluginPanel, ch string) tea.Cmd {
	if ch == "alt+enter" {
		if b, ok := d.currentControl(); ok {
			if b.ChildID != "" {
				return m.openSummaryTask(b.ChildID)
			}
			d.activate(b)
		}
		return nil
	}
	if len(d.controls) > 0 {
		d.focused = true
		d.focus = max(0, min(len(d.controls)-1, d.focus+render.Variant(ch == "alt+up", -1, 1)))
		y := d.controls[d.focus].Y
		d.top = max(y-d.height+1, min(d.top, y))
	}
	return nil
}
