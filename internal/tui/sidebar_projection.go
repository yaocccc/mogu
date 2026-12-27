package tui

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/threads"
)

// A list position owns both the painted line and its target. In particular,
// a subscribed session augments its history row; it isn't a second choice.
type sideItem struct {
	row            render.SessionRow
	scope          *daemonScope
	tab            *tab
	entry          sideEntry
	listed, hidden bool
	keepParent     bool
	liveOrder      int
	group          sidebarGroup
	section        string
	preview        bool
}

type sideChoices struct {
	draft *tab
	items []sideItem
}

// Number keys and cycling skip controls, never sessions.
func (m *Model) sidebarSessions() []sideItem {
	return slices.DeleteFunc(m.sideChoices().items, func(i sideItem) bool { return i.row.Kind != "" })
}

func (i sideItem) active() bool { return i.entry.status == "working" || i.entry.status == "input" }

func (i sideItem) keep() bool {
	t := i.tab
	if i.active() || i.row.Selected || i.keepParent {
		return true
	}
	if t == nil {
		return false
	}
	return t.unread || t.hasLocalInput() || t.creating || len(t.echoes) > 0 || t.unpublishedID != "" || t.logicalID == "" && t.file == ""
}

// Match a durable identity first. Files and handles are aliases within a
// single daemon, never evidence that two different logical IDs are equal.
func sideMatch(items []sideItem, id, file, session string) int {
	fallback := -1
	for n := range items {
		e := &items[n].entry
		if id != "" && e.sum.LogicalID != "" {
			if id == e.sum.LogicalID {
				return n
			}
			continue
		}
		if sameFile(file, e.sum.File) || session != "" && session == e.session {
			fallback = n
		}
	}
	return fallback
}

func replyModified(t *tab) int64 {
	meta := t.meta()
	w := meta.Working
	if w.Active || w.LineOnly || w.Ended.IsZero() || meta.Phase == proto.PhaseFailed ||
		meta.Status == proto.StatusWorking || meta.Status == proto.StatusWaiting || meta.Status == proto.StatusError {
		return meta.Modified
	}
	for j := len(t.snapshot.Items) - 1; j >= 0; j-- {
		item := &t.snapshot.Items[j]
		if item.Role == "user" || item.Error {
			break
		}
		if item.Role == "assistant" && (strings.TrimSpace(item.Text) != "" || item.DeferredBytes > 0 || len(item.Images) > 0) {
			return max(meta.Modified, w.Ended.UnixMilli())
		}
	}
	return meta.Modified
}

func (e *sideEntry) attach(r proto.SessionInfo) {
	s := &e.sum
	s.LogicalID, s.File = cmp.Or(s.LogicalID, r.LogicalID), cmp.Or(s.File, r.File)
	s.DelegatedBy = cmp.Or(s.DelegatedBy, r.DelegatedBy)
	s.Cwd, s.ProjectCwd = cmp.Or(s.Cwd, r.Cwd), cmp.Or(s.ProjectCwd, r.ProjectCwd)
	s.NativeDelete, s.DeleteAll = s.NativeDelete || r.NativeDelete, cmp.Or(s.DeleteAll, r.DeleteAll)
	s.Modified = max(s.Modified, r.Modified)
	s.LastUserAt = max(s.LastUserAt, r.LastUserAt)
	s.Name = cmp.Or(sessionTitle(r.Name, "", r.NativeID, r.LogicalID, r.Session), s.Name)
	e.backend = cmp.Or(e.backend, sessionOwnerBackend(r.Source, r.BackendID))
	e.session = cmp.Or(e.session, r.Session)
	e.name = cmp.Or(s.Name, e.name, liveTitle(r))
}

// Collect the foreground tabs and watched cards in their own namespaces.
// The live list can arrive before a subscription, or without one at all.
func (m *Model) sideLive(s *daemonScope, draft *tab) []sideItem {
	var tabs []*tab
	if s == &m.daemonScope {
		tabs = slices.Concat(m.tabs, m.summaries)
	} else {
		for t := range s.cards {
			tabs = append(tabs, t)
		}
	}
	slices.SortFunc(tabs, compareActive)
	items := make([]sideItem, 0, len(tabs))
	for _, t := range tabs {
		if t == draft || t.idleDraft() && !t.hasLocalInput() {
			continue
		}
		file := t.file
		if t.logicalID == "" && t.session == "" && !t.opening {
			// A failed import keeps its path on the tab, not as a session alias.
			file = ""
		}
		e := sideEntry{sum: proto.SessionSummary{LogicalID: t.logicalID, File: file, Cwd: t.cwd, ProjectCwd: t.projectCwd}, session: t.session}
		meta := t.meta()
		if t.summary != nil {
			e.attach(*t.summary)
			e.status = runningStatus(*t.summary)
		} else if t.matchesLive(meta.SessionInfo) || meta.Session == "" && meta.LogicalID == "" && meta.File == "" {
			e.attach(meta.SessionInfo)
			e.sum.Modified = replyModified(t)
		}
		if card, ok := s.cards[t]; ok {
			e.status, e.backend, e.name = card.status, cmp.Or(card.backend, e.backend), cmp.Or(card.title, e.name)
		} else {
			if e.backend == "" {
				e.backend = m.cardBackend(t)
			}
			if t.summary == nil {
				e.name = m.tabName(t)
			}
		}
		if e.status == "" {
			e.status = m.cardStatus(t)
		}
		i := sideItem{scope: s, tab: t, entry: e, hidden: t.activeHidden || s == &m.daemonScope && meta.Hidden || t.summary != nil && t.summary.Hidden}
		i.row.Selected = t == m.cur && !m.showDashboard(t)
		if n := sideMatch(items, t.logicalID, file, t.session); n >= 0 {
			// A subscription can briefly coexist with its discovery summary.
			if i.row.Selected || items[n].tab.summary != nil && t.summary == nil {
				items[n] = i
			}
			continue
		}
		items = append(items, i)
	}
	watched := s != &m.daemonScope && s.openedLive
	for _, r := range s.running {
		// mergeLive already validated parked handles and owns card activity.
		// Only a durable ID may supplement the card with live metadata.
		file := r.File
		if watched {
			file, r.Session = "", ""
		}
		if r.LogicalID == "" && file == "" && r.Session == "" {
			continue
		}
		n := sideMatch(items, r.LogicalID, file, r.Session)
		if n < 0 {
			// A remote handle needs a validated card to follow its owner.
			if s != &m.daemonScope && s != m.workspace {
				continue
			}
			n = len(items)
			items = append(items, sideItem{scope: s})
		}
		i := &items[n]
		i.entry.attach(r)
		if status := runningStatus(r); !watched && status != "" && (i.tab == nil || !i.tab.ready) {
			i.entry.status = status
		}
		i.hidden = i.hidden || r.Hidden
	}
	for n := range items {
		items[n].liveOrder = n
	}
	return items
}

func (m *Model) sessionItem(i sideItem, history *proto.SessionSummary, host string) (sideItem, bool) {
	s := i.scope
	e := &i.entry
	if history != nil {
		h := *history
		h.Modified = max(h.Modified, e.sum.Modified)
		h.LastUserAt = max(h.LastUserAt, e.sum.LastUserAt)
		h.LogicalID, h.File = cmp.Or(h.LogicalID, e.sum.LogicalID), cmp.Or(h.File, e.sum.File)
		h.DelegatedBy = cmp.Or(h.DelegatedBy, e.sum.DelegatedBy)
		h.ProjectCwd, h.Cwd = cmp.Or(h.ProjectCwd, e.sum.ProjectCwd), cmp.Or(h.Cwd, e.sum.Cwd)

		e.name = cmp.Or(e.sum.Name, summaryText(h), e.name)
		e.backend = cmp.Or(sessionOwnerBackend(h.Source, ""), e.backend)
		e.sum = h
		i.listed = true
	}
	h := e.sum
	if i.hidden || s.hidden[h.LogicalID] || s == &m.daemonScope && m.deleting(h.LogicalID, h.File) {
		return sideItem{}, false
	}
	var project string
	if !m.opts.SidebarByProject {
		root := cmp.Or(h.ProjectCwd, h.Cwd)
		project = baseName(root)
		if j := workspaceProject(s.projects, root); j >= 0 {
			project = cmp.Or(s.projects[j].Name, project)
		}
	}
	e.name = cmp.Or(e.name, m.summaryTitle(h))
	i.row = render.SessionRow{
		Name: e.name, Selected: i.row.Selected, Status: e.status, Short: s.backendShort(e.backend),
		Host: host, Project: project, Indented: m.opts.SidebarByProject,
	}
	if w := m.watches[s.key]; w != nil && (w.refused || w.incompatible || w.retry > 0) {
		i.row.Status = "error"
	}
	if !i.active() {
		i.row.Age = m.recentAge(time.Now().Add(s.skew), h.Modified)
	}
	return i, true
}

// Confirmed sends sort individually, including forks. Keep the original
// thread order for imported rows without a recorded send.
func (m *Model) sideHistory(live []sideItem, rows []proto.SessionSummary, host string) []sideItem {
	ws := m.sidebarScope()
	seen := make(map[string]bool)
	var nodes []threads.Node
	var history, out []sideItem
	for _, h := range rows {
		key := historyKey(h.LogicalID, h.File)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		i := sideItem{scope: ws}
		if n := sideMatch(live, h.LogicalID, h.File, h.Session); n >= 0 {
			if live[n].listed {
				continue
			}
			live[n].listed = true
			i = live[n]
		}
		if row, ok := m.sessionItem(i, &h, host); ok {
			if row.entry.sum.LastUserAt != 0 {
				out = append(out, row)
				continue
			}
			nodes = append(nodes, threads.Node{Path: key, Parent: historyKey(cmp.Or(h.DelegatedBy, h.ParentLogicalID), h.ParentFile), Modified: h.Modified})
			history = append(history, row)
		}
	}
	for _, node := range threads.Order(nodes) {
		i := history[node.Index]
		i.row.Depth = node.Depth
		out = append(out, i)
	}
	return out
}

func (m *Model) sideExtras(live []sideItem, host string) []sideItem {
	var extras []sideItem
	for _, i := range live {
		if i.listed {
			continue
		}
		if row, ok := m.sessionItem(i, nil, host); ok && row.keep() {
			extras = append(extras, row)
		}
	}
	return extras
}

// Join after merging and sorting by last send: a child can be running
// before publication, or while its parent is idle. Keep the first member's
// position and each session's own navigation target. The first 'active'
// rows (if any) are the live section; a family stays in one section.
func joinDelegates(rows []sideItem, active int) ([]sideItem, []sideItem) {
	if !slices.ContainsFunc(rows, func(i sideItem) bool { return i.entry.sum.DelegatedBy != "" }) {
		return rows[:active], rows[active:]
	}
	type key struct {
		host *daemonScope
		id   string
	}
	parents := make(map[key]int)
	for n, i := range rows {
		if h := i.entry.sum; h.LogicalID != "" && h.DelegatedBy == "" {
			parents[key{i.scope, h.LogicalID}] = n
		}
	}
	children := make(map[int][]sideItem)
	moved := make(map[int]int)
	for n, i := range rows {
		if p, ok := parents[key{i.scope, i.entry.sum.DelegatedBy}]; ok {
			if i.keep() {
				rows[p].keepParent = true
			}
			// History already orders idle families, including each child's
			// own forks. Move only live links and families entering In progress.
			if i.row.Depth > 0 && n >= active && p >= active && len(children[p]) == 0 {
				continue
			}
			moved[n] = p
			i.row.Depth = rows[p].row.Depth + 1
			children[p] = append(children[p], i)
		}
	}
	out := make([]sideItem, 0, len(rows))
	split := len(rows)
	for n, i := range rows {
		if n == active {
			split = len(out)
		}
		if p, ok := moved[n]; ok {
			n = p
		}
		if group, ok := children[n]; ok {
			if group != nil {
				out = append(out, rows[n])
				out = append(out, group...)
				children[n] = nil
			}
		} else {
			out = append(out, i)
		}
	}
	return out[:split], out[split:]
}

func compareLastUser(a, b sideItem) int {
	x, y := a.entry.sum, b.entry.sum
	if x.LastUserAt == 0 && y.LastUserAt == 0 {
		return 0 // stable history or live order when there is no send record
	}
	return cmp.Or(cmp.Compare(y.LastUserAt, x.LastUserAt), cmp.Compare(x.LogicalID, y.LogicalID))
}

func (s *sideChoices) list(rows []sideItem, ws *daemonScope, g sidebarGroup) {
	p := ws.pager(g.key)
	ordinary, hidden := 0, false
	for _, i := range rows {
		i.group = g
		if i.listed && !i.active() {
			ordinary++
			if ordinary > render.HistoryPreview && !p.expanded && !i.keep() {
				hidden = true
				continue
			}
		}
		s.items = append(s.items, i)
	}
	var mask render.HistoryAction
	waiting := p.waitingStart()
	if hidden || p.next != "" || waiting > 0 {
		mask |= render.HistoryMore
	}
	if p.expanded {
		mask |= render.HistoryLess
	}
	if mask != 0 {
		s.items = append(s.items, sideItem{group: g, preview: hidden, row: render.SessionRow{Kind: "pager", Pager: mask, Busy: ws.pagerBusy(p) || waiting >= 0}})
	}
}

func (m *Model) sideChoices() sideChoices {
	ws := m.sidebarScope()
	s := sideChoices{draft: ws.newEditor()}
	heading := func(section, name string, grouping bool) bool {
		open := !m.side.folded[section]
		s.items = append(s.items, sideItem{section: section, row: render.SessionRow{Kind: "heading", Name: name, Expanded: open, Grouping: grouping, Add: section == "projects", HostHeading: strings.HasPrefix(section, "host:")}})
		return open
	}
	var parked []*daemonScope
	for _, host := range m.parked {
		if len(host.cards) > 0 || host == ws {
			parked = append(parked, host)
		}
	}
	slices.SortFunc(parked, func(a, b *daemonScope) int { return cmp.Compare(a.key, b.key) })
	names := m.hostNames(parked, true)
	live := m.sideLive(ws, s.draft)
	var other []sideItem
	for _, host := range append(parked, &m.daemonScope) {
		if host != ws {
			other = append(other, m.sideExtras(m.sideLive(host, nil), names[host.key])...)
		}
	}
	if m.opts.SidebarByProject {
		if !heading("projects", m.tr("Projects", "项目"), true) {
			return s
		}
		groups := m.sidebarGroups()
		byRoot := map[string][]sideItem{}
		// Bind all published rows before assigning extra work. A checkout
		// may itself be a project, but its indexed owner still wins.
		for _, g := range groups {
			if !g.expanded && g.root != "" {
				continue
			}
			_, history := m.groupRecent(g)
			byRoot[g.root] = m.sideHistory(live, history, names[ws.key])
		}
		// A collapsed owner's history is not paged, but its recorded
		// membership still takes precedence over an active checkout.
		for _, h := range ws.recent {
			if h.ProjectCwd != "" {
				if n := sideMatch(live, h.LogicalID, h.File, h.Session); n >= 0 {
					live[n].entry.sum.ProjectCwd = h.ProjectCwd
				}
			}
		}
		for _, i := range m.sideExtras(live, names[ws.key]) {
			root := ws.groupRoot(i.entry.sum)
			byRoot[root] = append(byRoot[root], i)
		}
		for _, g := range groups {
			p := ws.groupPages[g.key]
			rows := byRoot[g.root]
			if g.root == "" && len(rows) == 0 && ws.recentPages.next == "" && p.next == "" && !p.busy && !p.expanded {
				continue
			}

			row := render.SessionRow{Kind: "project", Name: cmp.Or(g.name, baseName(g.root)), Expanded: g.expanded, Actions: g.root != "", Add: g.root != ""}
			s.items = append(s.items, sideItem{group: g, row: row})
			if g.expanded {
				slices.SortStableFunc(rows, compareLastUser)
				_, rows = joinDelegates(rows, 0)
				s.list(rows, ws, g)
			}
		}
		// Other daemons contribute live work, not workspace projects or
		// project actions. Keep their rows out of the last local group.
		for len(other) > 0 {
			host := other[0].scope
			n := 0
			for n < len(other) && other[n].scope == host {
				n++
			}
			if heading("host:"+host.key, names[host.key], false) {
				slices.SortStableFunc(other[:n], compareLastUser)
				_, rows := joinDelegates(other[:n], 0)
				s.items = append(s.items, rows...)
			}
			other = other[n:]
		}
		return s
	}
	history := ws.recent
	if n := ws.recentPages.waitingStart(); n >= 0 {
		history = history[:n]
	}
	rows := m.sideHistory(live, history, names[ws.key])
	rows = append(rows, m.sideExtras(live, names[ws.key])...)
	var working, idle []sideItem
	for n := range other {
		other[n].liveOrder = len(live) + n
	}
	for _, i := range append(rows, other...) {
		if i.active() {
			working = append(working, i)
		} else {
			idle = append(idle, i)
		}
	}
	slices.SortStableFunc(working, func(a, b sideItem) int {
		return cmp.Or(compareLastUser(a, b), cmp.Compare(a.liveOrder, b.liveOrder))
	})
	slices.SortStableFunc(idle, compareLastUser)
	working, idle = joinDelegates(append(working, idle...), len(working))
	if heading("working", m.tr("In progress", "进行中"), true) {
		s.items = append(s.items, working...)
	}
	s.items = append(s.items, sideItem{row: render.SessionRow{Kind: "spacer"}})
	if heading("idle", m.tr("Idle", "空闲"), false) {
		s.list(idle, ws, sidebarGroup{})
		if ws.recentPages.waitingStart() == 0 {
			s.items = append(s.items, sideItem{row: render.SessionRow{Kind: "notice", Name: m.tr("Loading titles…", "加载标题中…")}})
		}
	}
	return s
}
