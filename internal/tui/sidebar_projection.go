package tui

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/sidebar"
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
	activity       sidebar.Activity
	liveOrder      int
	group          sidebar.Group
	section        string
	preview        bool
}

// Each projection owns one temporary set of live matches per daemon.
// Only these scratch rows get marked listed, never the tabs or cursor pages.
type sideSource struct {
	scope     *daemonScope
	live      []sideItem
	host      string
	now       time.Time
	lang      i18n.Language
	byProject bool
	offline   bool
}

type sideChoices struct {
	draft *tab
	items []sideItem
}

// Number keys and cycling skip controls, never sessions.
func (m *Model) sidebarSessions() []sideItem {
	return slices.DeleteFunc(m.sideChoices().items, func(i sideItem) bool { return i.row.Kind != "" })
}

func (i sideItem) keep() bool {
	t := i.tab
	if i.activity.Active() || i.row.Selected {
		return true
	}
	if t == nil {
		return false
	}
	return t.unread || t.hasLocalInput() || t.creating || len(t.echoes) > 0 || t.unpublishedID != "" || t.logicalID == "" && t.file == ""
}

func (e *sideEntry) ref() sessionRef {
	return sessionRef{e.sum.LogicalID, e.sum.File, e.session}
}

// Take the first durable match even if an alias appeared earlier. Without
// one, keep the last matching alias in this daemon's discovery order.
func sideMatch(items []sideItem, id, file, session string) int {
	want := sessionRef{id, file, session}
	fallback := -1
	for n := range items {
		switch want.match(items[n].entry.ref()) {
		case logicalMatch:
			return n
		case aliasMatch:
			fallback = n
		}
	}
	return fallback
}

func (i *sideItem) attach(r proto.SessionInfo) {
	e := &i.entry
	if useTitle := sidebar.MergeLive(&e.sum, r); useTitle {
		i.row.Name = cmp.Or(liveTitle(r), i.row.Name)
	}
	e.workingStartedAt = max(e.workingStartedAt, r.WorkingStartedAt)
	e.backend = cmp.Or(e.backend, sessionOwnerBackend(r.Source, r.BackendID))
	e.session = cmp.Or(e.session, r.Session)
}

// Collect the foreground tabs and watched cards in their own namespaces.
// The live list can arrive before a subscription, or without one at all.
func (m *Model) sideLive(s *daemonScope, draft *tab, host string) sideSource {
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
		if t == draft || t.isChild() || t.idleDraft() && !t.hasLocalInput() {
			continue
		}
		file := t.file
		if t.logicalID == "" && t.session == "" && !t.opening {
			// A failed import keeps its path on the tab, not as a session alias.
			file = ""
		}
		i := sideItem{scope: s, tab: t}
		e := &i.entry
		e.sum = proto.SessionSummary{LogicalID: t.logicalID, File: file, Cwd: t.cwd, ProjectCwd: t.projectCwd}
		e.session = t.session
		meta := t.meta()
		if t.summary != nil {
			i.attach(*t.summary)
			i.activity.Status = sidebar.RunningStatus(*t.summary)
		} else if t.matchesLive(meta.SessionInfo) || meta.Session == "" && meta.LogicalID == "" && meta.File == "" {
			i.attach(meta.SessionInfo)
			e.sum.Modified = sidebar.ReplyModified(&t.snapshot)
		}
		if card, ok := s.cards[t]; ok {
			i.activity.Status, e.backend = card.status, cmp.Or(card.backend, e.backend)
		} else if e.backend == "" {
			e.backend = m.cardBackend(t)
		}
		if i.activity.Status == "" {
			i.activity.Status = t.cardStatus()
		}
		i.hidden = t.activeHidden || s == &m.daemonScope && meta.Hidden || t.summary != nil && t.summary.Hidden
		i.row.Selected = t == m.cur
		if n := sideMatch(items, t.logicalID, file, t.session); n >= 0 {
			// A subscription can briefly coexist with its discovery summary.
			if i.row.Selected || items[n].tab.summary != nil && t.summary == nil {
				items[n] = i
			}
			continue
		}
		items = append(items, i)
	}
	w := m.watches[s.key]
	src := sideSource{
		scope: s, live: items, host: host, now: time.Now().Add(s.skew), lang: m.opts.Theme.Language,
		byProject: m.opts.SidebarByProject, offline: w != nil && (w.refused || w.incompatible || w.retry > 0),
	}
	src.mergeRunning(s == &m.daemonScope, s == m.workspace)
	return src
}

func (src *sideSource) mergeRunning(foreground, workspace bool) {
	s, items := src.scope, src.live
	watched := !foreground && s.openedLive
	for _, r := range s.running {
		if r.DelegatedBy != "" {
			continue
		}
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
			// A remote handle needs a validated card. A hidden record can
			// still mask a cached parent title without becoming a target.
			if !foreground && !workspace && !r.Hidden {
				continue
			}
			n = len(items)
			items = append(items, sideItem{scope: s})
		}
		i := &items[n]
		i.attach(r)
		if status := sidebar.RunningStatus(r); !watched && status != "" && (i.tab == nil || !i.tab.ready) {
			i.activity.Status = status
		}
		i.hidden = i.hidden || r.Hidden
	}
	// Project after merging the parent's own metadata. Never attach a
	// child's handle, title or controls to the parent.
	for _, child := range s.running {
		parent, status := child.DelegatedBy, sidebar.VisibleStatus(child)
		if parent == "" || status == "" {
			continue
		}
		n := sideMatch(items, parent, "", "")
		if n < 0 {
			n = len(items)
			items = append(items, sideItem{scope: s})
			items[n].entry.sum.LogicalID = parent
		}
		items[n].activity.AddChild(child.LogicalID, status)
	}
	for n := range items {
		items[n].liveOrder = n
	}
	src.live = items
}

func (src *sideSource) sessionItem(i sideItem, history *proto.SessionSummary) (sideItem, bool) {
	s := src.scope
	e := &i.entry
	id := e.sum.LogicalID
	if history != nil && history.LogicalID != "" {
		id = history.LogicalID
	}
	if p := s.parents[id]; p != nil && p.row.LogicalID != "" {
		history = &p.row
	}
	visibility := s.visibility(id)
	if i.hidden {
		visibility = parentArchived
	}
	waiting := i.activity.WaitingChild != ""
	if visibility != parentVisible || waiting && history == nil && i.tab == nil && e.session == "" {
		// An archived parent offers only its waiting child. While checking
		// active work, keep its focus identity but no parent target.
		name := src.lang.Text("Subtask waiting", "子任务待应答")
		if !waiting {
			// The parent's own tab may still be working after its last
			// child retires. Only live child work warrants a placeholder.
			if visibility != parentUnverified || !slices.ContainsFunc(s.running, func(child proto.SessionInfo) bool {
				return child.DelegatedBy == id && sidebar.VisibleStatus(child) == "working"
			}) {
				return sideItem{}, false
			}
			i.activity.Status = "working"
			name = src.lang.Text("Subtask running", "子任务进行中")
		}
		i.hidden, i.tab = true, nil
		*e = sideEntry{sum: proto.SessionSummary{LogicalID: id}}
		i.row = render.SessionRow{Name: name, Host: src.host, Status: i.activity.Status, ChildInput: waiting}
		return i, true
	}
	if history != nil {
		if useTitle := sidebar.MergeHistory(&e.sum, *history); useTitle {
			i.row.Name = summaryText(*history)
		}
		e.backend = cmp.Or(sessionOwnerBackend(history.Source, ""), e.backend)
	}
	h := e.sum
	var project string
	if !src.byProject {
		root := cmp.Or(h.ProjectCwd, h.Cwd)
		project = baseName(root)
		if j := workspaceProject(s.projects, root); j >= 0 {
			project = cmp.Or(s.projects[j].Name, project)
		}
	}
	if i.tab != nil && i.tab.summary == nil {
		i.row.Name = s.scopeTabName(i.tab, history, src.lang)
	}
	if i.row.Name == "" {
		i.row.Name = summaryTitle(h, src.lang)
	}
	i.row.Status, i.row.Short = i.activity.Status, s.backendShort(e.backend)
	i.row.ChildInput = i.activity.WaitingChild != ""
	i.row.Host, i.row.Project, i.row.Indented = src.host, project, src.byProject
	if src.offline {
		i.row.Status = "error"
	}
	if !i.activity.Active() {
		i.row.Age = src.recentAge(h.Modified)
	}
	return i, true
}

// Confirmed sends sort individually, including forks. Keep the original
// thread order for imported rows without a recorded send.
func (src *sideSource) history(rows []proto.SessionSummary) []sideItem {
	live := src.live
	seen := make(map[string]bool, len(rows))
	out := make([]sideItem, 0, len(rows))
	var nodes []threads.Node
	var history []sideItem
	for _, h := range rows {
		if h.DelegatedBy != "" {
			continue
		}
		key := historyKey(h.LogicalID, h.File)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		i := sideItem{scope: src.scope, listed: true}
		if n := sideMatch(live, h.LogicalID, h.File, h.Session); n >= 0 {
			if live[n].listed {
				continue
			}
			live[n].listed = true
			i = live[n]
		}
		if row, ok := src.sessionItem(i, &h); ok {
			if row.entry.sum.LastUserAt != 0 {
				out = append(out, row)
				continue
			}
			nodes = append(nodes, threads.Node{Path: key, Parent: historyKey(h.ParentLogicalID, h.ParentFile), Modified: h.Modified})
			history = append(history, row)
		}
	}
	for _, node := range threads.Order(nodes) {
		out = append(out, history[node.Index])
	}
	return out
}

func (src *sideSource) extras() []sideItem {
	var extras []sideItem
	for _, i := range src.live {
		if i.listed {
			continue
		}
		if row, ok := src.sessionItem(i, nil); ok && row.keep() {
			extras = append(extras, row)
		}
	}
	return extras
}

func (i *sideItem) order() sidebar.Order {
	key := sidebar.Order{ID: i.entry.sum.LogicalID, LastUserAt: i.entry.sum.LastUserAt, Live: i.liveOrder}
	if key.LastUserAt == 0 && i.activity.Active() {
		key.StartedAt, key.PendingAt = i.entry.workingStartedAt, i.tab.pendingFirstSendAt()
	}
	return key
}

func (s *sideChoices) list(rows []sideItem, ws *daemonScope, g sidebar.Group) {
	p := ws.pager(g.Key)
	ordinary, hidden := 0, false
	for _, i := range rows {
		i.group = g
		if i.listed && !i.activity.Active() {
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
		busy := ws.pagerBusy(p) || waiting >= 0
		quiet := p.refreshingHead() || waiting < 0 && len(p.pages) > 0 && (!p.busy || p.cursor == "")
		s.items = append(s.items, sideItem{group: g, preview: hidden, row: render.SessionRow{Kind: "pager", Pager: mask, Busy: busy, Quiet: busy && quiet}})
	}
}

func (s *sideChoices) projects(src *sideSource, groups []sidebar.Group) {
	ws, live := src.scope, src.live
	byRoot := map[string][]sideItem{}
	// Bind all published rows before assigning extra work. A checkout
	// may itself be a project, but its indexed owner still wins.
	for _, g := range groups {
		if !g.Expanded && g.Root != "" {
			continue
		}
		_, history := ws.groupRecent(g)
		byRoot[g.Root] = src.history(history)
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
	for _, i := range src.extras() {
		membership := i.entry.sum
		if i.hidden && ws.visibility(membership.LogicalID) == parentUnverified {
			// Keep the known group without copying a private path or
			// any controls back to the neutral target.
			membership = ws.parents[membership.LogicalID].row
		}
		root := sidebar.GroupRoot(ws.projects, membership)
		byRoot[root] = append(byRoot[root], i)
	}
	for _, g := range groups {
		p := ws.groupPages[g.Key]
		rows := byRoot[g.Root]
		if g.Root == "" && len(rows) == 0 && ws.recentPages.next == "" && p.next == "" && !p.busy && !p.expanded {
			continue
		}

		row := render.SessionRow{Kind: "project", Name: cmp.Or(g.Name, baseName(g.Root)), Expanded: g.Expanded, Actions: g.Root != "", Add: g.Root != ""}
		if !g.Expanded && slices.ContainsFunc(rows, func(i sideItem) bool { return i.activity.WaitingChild != "" }) {
			row.Name = "● " + row.Name
		}
		s.items = append(s.items, sideItem{group: g, row: row})
		if g.Expanded {
			sidebar.Sort(rows, (*sideItem).order)
			s.list(rows, ws, g)
		}
	}
}

// Split in place on the temporary history buffer, not on cursor pages.
// Remote live positions follow the workspace's discovery order.
func (src *sideSource) byStatus(other []sideItem) (working, idle []sideItem) {
	ws := src.scope
	rows := src.history(ws.recentPages.visibleRows(ws.recent))
	rows = append(rows, src.extras()...)
	for n := range other {
		other[n].liveOrder = len(src.live) + n
	}
	rows = append(rows, other...)
	working = rows[:0]
	for _, i := range rows {
		if i.activity.Active() {
			working = append(working, i)
		} else {
			idle = append(idle, i)
		}
	}
	return working, idle
}

func (m *Model) sideChoices() sideChoices {
	ws := m.sidebarScope()
	s := sideChoices{draft: ws.newEditor()}
	heading := func(section, name string, grouping bool) bool {
		open := !m.side.folded[section]
		s.items = append(s.items, sideItem{section: section, row: render.SessionRow{Kind: "heading", Name: name, Expanded: open, Grouping: grouping, Add: section == "projects", HostHeading: strings.HasPrefix(section, "host:")}})
		return open
	}
	if m.opts.SidebarByProject && !heading("projects", m.tr("Projects", "项目"), true) {
		return s
	}
	var parked []*daemonScope
	for _, host := range m.parked {
		if len(host.cards) > 0 || len(host.parents) > 0 || host == ws {
			parked = append(parked, host)
		}
	}
	slices.SortFunc(parked, func(a, b *daemonScope) int { return cmp.Compare(a.key, b.key) })
	names := m.hostNames(parked, true)
	local := m.sideLive(ws, s.draft, names[ws.key])
	if local.byProject {
		s.projects(&local, m.sidebarGroups())
	}
	var other []sideItem
	for _, host := range append(parked, &m.daemonScope) {
		if host == ws {
			continue
		}
		remote := m.sideLive(host, nil, names[host.key])
		rows := remote.extras()
		// Other daemons contribute live work, not workspace projects or
		// project actions. Never extend the last local group with their rows.
		if !local.byProject {
			other = append(other, rows...)
		} else if len(rows) > 0 && heading("host:"+host.key, remote.host, false) {
			sidebar.Sort(rows, (*sideItem).order)
			s.items = append(s.items, rows...)
		}
	}
	if local.byProject {
		return s
	}
	working, idle := local.byStatus(other)
	if heading("working", m.tr("In progress", "进行中"), true) {
		sidebar.SortWorking(working, (*sideItem).order)
		s.items = append(s.items, working...)
	}
	s.items = append(s.items, sideItem{row: render.SessionRow{Kind: "spacer"}})
	if heading("idle", m.tr("Idle", "空闲"), false) {
		sidebar.Sort(idle, (*sideItem).order)
		s.list(idle, ws, sidebar.Group{})
		if ws.recentPages.waitingStart() == 0 && !ws.recentPages.refreshingHead() {
			s.items = append(s.items, sideItem{row: render.SessionRow{Kind: "notice", Name: m.tr("Loading titles…", "加载标题中…")}})
		}
	}
	return s
}
