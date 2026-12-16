package tui

import (
	"cmp"
	"path/filepath"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/threads"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// The sidebar is pi-goui's (render.Sidebar): project header, RECENTS of the
// current project (threaded), + New session, the open-session cards and the
// workspace's plugin panel. Active includes open tabs, watched hosts and
// newly reported questions. Glue here maps state onto
// render.SidebarContext and resolves pointer/keyboard targets with the same
// geometry.

// sideState is the sidebar's presentation state (pointer and scrolling).
type sideState struct {
	pointerKnown       bool
	pointerX, pointerY int // screen cells
	historyOffset      int
	openOffset         int
	pluginOffset       int
	tooltip            *sidebarTooltip
}

// sideEntry is one RECENTS row: a saved session of the project, or a
// running session without a file yet (so another client can attach).
type sideEntry struct {
	sum     proto.SessionSummary
	depth   int
	session string // running handle, if any
	status  string // "working"/"input" while running and active, else ""
	name    string
}

// runningStatus maps a running session to the RECENTS icon state; idle
// running sessions get none.
func runningStatus(s proto.SessionInfo) string {
	switch {
	case s.Status == proto.StatusWaiting:
		return "input"
	case s.Status == proto.StatusWorking || s.Phase == proto.PhaseStarting:
		return "working"
	}
	return ""
}

// sideEntries lists the project's sessions in threaded order. Running
// sessions of the project that the listing lacks (no file yet, or not
// rescanned) are added.
func (m *Model) sideEntries() []sideEntry {
	ws := m.sidebarScope()
	running := map[string]proto.SessionInfo{}
	for _, s := range ws.running {
		if key := historyKey(s.LogicalID, s.File); key != "" {
			running[key] = s
		}
	}
	seen := map[string]bool{}
	var list []sideEntry
	attach := func(e *sideEntry, s proto.SessionInfo) {
		e.session, e.status = s.Session, runningStatus(s)
		e.sum.Modified = max(e.sum.Modified, s.Modified)
	}
	waiting := ws.recentPages.waitingStart()
	for i, s := range ws.recent {
		key := historyKey(s.LogicalID, s.File)
		if key == "" || seen[key] || ws.hidden[s.LogicalID] || running[key].Hidden {
			continue
		}
		seen[key] = true
		if waiting >= 0 && i >= waiting {
			continue
		}
		e := sideEntry{sum: s}
		if r, ok := running[key]; ok {
			attach(&e, r)
		}
		list = append(list, e)
	}
	for _, s := range ws.running {
		key := historyKey(s.LogicalID, s.File)
		if s.Hidden || ws.hidden[s.LogicalID] || filepath.Clean(s.Cwd) != filepath.Clean(ws.cwd) || (key != "" && seen[key]) {
			continue
		}
		if key != "" {
			seen[key] = true
		}
		e := sideEntry{sum: proto.SessionSummary{NativeDelete: s.NativeDelete, DeleteAll: s.DeleteAll, LogicalID: s.LogicalID, ParentLogicalID: s.ParentLogicalID, File: s.File, NativeID: s.NativeID, Name: s.Name, Cwd: s.Cwd, Modified: s.Modified}}
		if s.Title != "New session" {
			e.sum.FirstMessage = s.Title
		}
		attach(&e, s)
		list = append(list, e)
	}
	// Ported from pi-goui internal/core/session/threads.go. The wire
	// identifies parents by logical ID or file, without a fork source-ID check.
	nodes := make([]threads.Node, len(list))
	for i, e := range list {
		s := e.sum
		nodes[i] = threads.Node{Path: historyKey(s.LogicalID, s.File), Parent: historyKey(s.ParentLogicalID, s.ParentFile), Modified: s.Modified}
	}
	out := make([]sideEntry, 0, len(list))
	for _, row := range threads.Order(nodes) {
		e := list[row.Index]
		e.depth = row.Depth
		e.name = m.entryName(ws, e)
		out = append(out, e)
	}
	return out
}

func (m *Model) entryName(ws *daemonScope, e sideEntry) string {
	if t := firstMatch(ws.tabs, func(t *tab) bool { return sameFile(t.file, e.sum.File) }); t != nil && t.meta().Name != "" {
		return t.meta().Name
	}
	if e.session != "" {
		live := firstMatch(ws.running, func(s proto.SessionInfo) bool { return s.Session == e.session })
		if name := liveTitle(live); name != "" && (live.Name != "" || e.sum.Name == "") {
			return name
		}
	}
	return m.summaryTitle(e.sum)
}

func liveTitle(s proto.SessionInfo) string {
	return sessionTitle(s.Name, s.Title, s.NativeID, s.LogicalID, s.Session)
}

// The sidebar keyboard order is project, RECENTS, New session, Active.
type sideChoices struct {
	recent  []sideEntry
	open    []*tab
	remote  map[*tab]*daemonScope
	waiting []proto.SessionInfo // foreground questions without an open tab
}

func (m *Model) sideChoices() sideChoices {
	s := sideChoices{recent: m.sideEntries(), open: m.listedTabs()}
	if len(m.parked) > 0 {
		s.remote = make(map[*tab]*daemonScope)
		for _, host := range m.parked {
			for t := range host.cards {
				s.open = append(s.open, t)
				s.remote[t] = host
			}
		}
		// Tab IDs are allocated once across all daemons. A host switch
		// shouldn't move the row under the pointer.
		slices.SortFunc(s.open, func(a, b *tab) int { return cmp.Compare(a.id, b.id) })
	}
	s.waiting = m.unopenedQuestions()
	return s
}

// Questions from other clients appear immediately without creating a tab or
// subscription. Only this daemon's tabs can claim one of its live handles.
func (m *Model) unopenedQuestions() []proto.SessionInfo {
	if m.conn == nil || m.negotiating {
		return nil
	}
	var rows []proto.SessionInfo
	var seen map[string]bool
	for _, r := range m.running {
		if r.Status != proto.StatusWaiting || r.Session == "" || r.Hidden || m.hidden[r.LogicalID] {
			continue
		}
		if seen == nil {
			seen = make(map[string]bool)
			for _, t := range m.tabs {
				seen[t.session] = true
				seen[historyKey(t.logicalID, t.file)] = true
			}
		}
		key := liveKey(r)
		if seen[r.Session] || seen[key] || m.closedLive[key] {
			continue
		}
		seen[r.Session], seen[key] = true, true
		rows = append(rows, r)
	}
	return rows
}

func (s sideChoices) newRow() int      { return len(s.recent) + 1 }
func (s sideChoices) activeCount() int { return len(s.open) + len(s.waiting) }
func (s sideChoices) last() int        { return s.newRow() + s.activeCount() }

// Active keeps open tabs in their original order, followed by live summaries.
func (s sideChoices) activeAt(i int) (*tab, *proto.SessionInfo) {
	if i < len(s.open) {
		return s.open[i], nil
	}
	return nil, &s.waiting[i-len(s.open)]
}

func (m *Model) selectActive(s sideChoices, i int) tea.Cmd {
	t, r := s.activeAt(i)
	if t != nil {
		return m.activateCard(s, t)
	}
	return m.openRecent(recentTarget{logicalID: r.LogicalID, file: r.File, session: r.Session, cwd: r.Cwd})
}

func (e sideEntry) key() string { return cmp.Or(historyKey(e.sum.LogicalID, e.sum.File), e.session) }

func (m *Model) setSideRunning(live []proto.SessionInfo) {
	m.updateSideChoices(func() {
		m.running = live
		pruneClosed(m.closedLive, live, true)
	})
}

// Follow the selected RECENTS entry or Active card across live updates.
// If it disappeared, focus New session instead of another host's tab.
func (m *Model) updateSideChoices(update func()) {
	if !m.sideFocus {
		update()
		return
	}
	before := m.sideChoices()
	at := min(max(0, m.choice), before.last())
	update()
	after := m.sideChoices()
	switch {
	case at == 0:
		m.choice = 0
	case at == before.newRow():
		m.choice = after.newRow()
	case at > before.newRow():
		t, live := before.activeAt(at - before.newRow() - 1)
		if t != nil {
			m.choice = after.newRow() + 1 + slices.Index(after.open, t)
			return
		}
		m.choice = after.newRow()
		if j := slices.IndexFunc(after.waiting, func(r proto.SessionInfo) bool { return r.Session == live.Session }); j >= 0 {
			m.choice += len(after.open) + 1 + j
		}
	default:
		key := before.recent[at-1].key()
		i := slices.IndexFunc(after.recent, func(e sideEntry) bool { return e.key() == key })
		if i < 0 {
			i = len(after.recent)
		}
		m.choice = i + 1
	}
}

func (m *Model) activeChoice() int {
	s := m.sideChoices()
	// An unlisted draft has index -1 and lands on New session.
	return s.newRow() + 1 + slices.Index(s.open, m.cur)
}

func (m *Model) selectEntry(e sideEntry) tea.Cmd {
	if s := m.workspace; s != nil {
		// Re-resolve durable rows on the workspace connection. Never send
		// an ephemeral handle to another daemon process.
		if e.sum.LogicalID != "" || e.sum.File != "" {
			e.session = ""
		}
		return m.inWorkspace(true, func() tea.Cmd {
			if e.session != "" && (s.info.StartedAt == 0 || m.info.PID != s.info.PID || m.info.StartedAt != s.info.StartedAt) {
				return m.warn(m.tr("Session no longer available", "会话已不可用"))
			}
			return m.selectEntry(e)
		})
	}
	return m.openRecent(recentTarget{logicalID: e.sum.LogicalID, file: e.sum.File, session: e.session, cwd: e.sum.Cwd})
}

func (m *Model) editRecent(e sideEntry, action func(target) tea.Cmd) tea.Cmd {
	if m.workspace != nil {
		e.session = "" // use the durable identity, not the previous connection's handle
	}
	return m.inWorkspace(true, func() tea.Cmd {
		return action(summaryTarget(e.sum, e.session, e.name))
	})
}

func (m *Model) sidebarKey(ch string) tea.Cmd {
	match := m.opts.Keys.Matcher(ch)
	if match("tui.select.cancel") || match("mogu.sidebar.focus") {
		m.sideFocus = false
		return nil
	}
	delta := selectionDelta(match, 10)
	confirm := match("tui.select.confirm")
	// The sidebar renames with F2 only; ^R opens the resume list elsewhere.
	rename := match("mogu.session.rename")
	if delta == 0 && !confirm && !rename && !match("mogu.session.delete") && !match("app.session.delete") {
		return nil
	}
	s := m.sideChoices()
	if delta != 0 {
		target := min(max(0, m.choice+delta), s.last())
		if delta > 0 && m.choice < len(s.recent) && len(s.recent)-target <= 3 {
			if cmd := m.moreRecent(); cmd != nil {
				// A page-down across the boundary stays on the last known
				// session instead of jumping into the open cards.
				m.choice = min(target, len(s.recent))
				return cmd
			}
		}
		m.choice = target
		return nil
	}
	if confirm {
		m.sideFocus = false
		m.choice = min(max(0, m.choice), s.last())
	}
	edit := render.Variant(rename, m.askRename, m.askDelete)
	switch i := m.choice; {
	case i == 0 && confirm:
		return m.openProjectPicker()
	case i == s.newRow() && confirm:
		return m.newDraft()
	case i > 0 && i < s.newRow():
		e := s.recent[i-1]
		if confirm {
			return m.selectEntry(e)
		}
		return m.editRecent(e, edit)
	case i > s.newRow() && i <= s.last():
		index := i - s.newRow() - 1
		if confirm {
			return m.selectActive(s, index)
		}
		t, _ := s.activeAt(index)
		if t == nil || s.remote[t] != nil {
			return m.notice(m.tr("Open this session first to rename or delete it", "请先打开该会话再改名或删除"))
		}
		return edit(t.target())
	}
	return nil
}

// cardStatus maps a tab to pi-goui's card states.
func (m *Model) cardStatus(t *tab) string {
	meta := t.meta()
	switch {
	case t.ready && (meta.Phase == proto.PhaseFailed || meta.Status == proto.StatusError):
		return "error"
	case t.ready && (meta.Status == proto.StatusWaiting || len(meta.Dialogs) > 0):
		return "input"
	case t.sending || t.creating || (t.ready && (meta.Status == proto.StatusWorking || meta.Phase == proto.PhaseStarting)):
		return "working"
	case t.unread:
		return "done"
	}
	return "idle"
}

// sideX is the sidebar's first screen column; sideW its width.
func (m *Model) sideX() int {
	return render.Variant(m.sideLeft() || m.lay.fullSide, 0, m.width-m.lay.sideW)
}

// sideContentX returns the screen bounds of the sidebar's content cells.
func (m *Model) sideContent() (start, width int) {
	s, w := render.SidebarContentBounds(m.lay.sideW, m.sideLeft() || m.lay.fullSide)
	return m.sideX() + s, w
}

func (m *Model) inSide(x int) bool {
	return m.lay.sideW > 0 && x >= m.sideX() && x < m.sideX()+m.lay.sideW
}

func (m *Model) inSideContent(x int) bool {
	s, w := m.sideContent()
	return m.lay.sideW > 0 && x >= s && x < s+w
}

// sidebarContext builds the render context for a sidebar of height h.
func (m *Model) sidebarContext(h int) (render.SidebarContext, sideChoices) {
	s := m.sideChoices()
	ws := m.sidebarScope()
	ctx := render.SidebarContext{
		OnLeft: m.sideLeft() || m.lay.fullSide, Home: ws.info.Home,
		OpenCount: s.activeCount(), OpenOffset: m.side.openOffset,
		HistoryOffset: m.side.historyOffset, Frame: m.frame,
		Connected: m.workspaceOnline(), DaemonName: m.daemonName(),
	}
	if (m.workspace != nil || m.conn != nil) && slices.Contains(ws.info.Features, proto.FeaturePlugins) {
		ctx.Plugins = m.visibleSidebarCards(ws.info.PluginSidebar)
		ctx.PluginActions = ctx.Connected && slices.Contains(ws.info.Features, proto.FeaturePluginActions)
		ctx.PluginScroll = m.side.pluginOffset
		_, ctx.Usage = m.footerMeters()
		if f := m.pluginFooter(); f != nil {
			if f.Variant == "minimal" && len(ctx.Usage) > 1 {
				ctx.Usage[0].More = len(ctx.Usage) - 1
				ctx.Usage = ctx.Usage[:1]
			}
			ctx.UsageMore = f.Popover != "none" && len(m.footerDetails()) > 0
		}
	}
	if ws.projectsKnown {
		ctx.ProjectCount = len(ws.projects)
		if ws.selected.Cwd != "" {
			if i := findProject(ws.projects, ws.selected, false); i >= 0 {
				ctx.ProjectName, ctx.ProjectCwd = ws.projects[i].Name, ws.projects[i].Cwd
			}
		}
	} else {
		ctx.ProjectName, ctx.ProjectCwd, ctx.ProjectCount = baseName(ws.cwd), ws.cwd, len(ws.dirs)
	}
	entries := s.recent
	if len(entries) == 0 && ws.recentPages.waitingStart() >= 0 {
		ctx.History = []string{m.tr("Loading titles…", "加载标题中…")}
	}
	for _, e := range entries {
		ctx.History = append(ctx.History, e.name)
		ctx.HistoryDepth = append(ctx.HistoryDepth, e.depth)
		ctx.HistoryStatus = append(ctx.HistoryStatus, e.status)
	}
	layout := render.SidebarGeometry(h, ctx)
	// Keep the keyboard selection visible and highlighted.
	if m.sideFocus {
		switch i := m.choice - 1; {
		case m.choice == 0:
			ctx.FocusRow = layout.ProjectRow + 1
		case i == len(entries):
			ctx.FocusRow = max(0, layout.NewRow+1)
		case i >= 0 && i < len(entries):
			if layout.HistoryCount > 0 {
				ctx.HistoryOffset = min(i, max(layout.HistoryOffset, i-layout.HistoryCount+1))
				m.side.historyOffset = ctx.HistoryOffset
			}
			ctx.HistoryHovered = make([]bool, len(entries))
			ctx.HistoryHovered[i] = true
		default:
			open := m.choice - s.newRow() - 1
			if open >= 0 && open < ctx.OpenCount && layout.OpenCount > 0 {
				ctx.OpenOffset = min(open, max(layout.OpenOffset, open-layout.OpenCount+1))
				m.side.openOffset = ctx.OpenOffset
			}
		}
		return ctx, s
	}
	if !m.side.pointerKnown || !m.pointerInteractive() || m.usageHover.shown {
		return ctx, s
	}
	x, y := m.side.pointerX, m.side.pointerY
	if m.inSideContent(x) && y < h {
		if y == layout.NewRow {
			ctx.NewHover = render.SidebarNewChat // Mogu has no "more" menu
		}
		if row := y - layout.HistoryStart; len(entries) > 0 && row >= 0 && row < layout.HistoryCount*render.SidebarHistoryRows {
			ctx.HistoryHovered = make([]bool, len(entries))
			ctx.HistoryHovered[layout.HistoryOffset+row/render.SidebarHistoryRows] = true
		}
	}
	return ctx, s
}

// pointerInteractive is false while a popup or project dialog owns the
// screen.
func (m *Model) pointerInteractive() bool {
	return len(m.modals) == 0 && !m.sideFocus && m.picker == nil && m.form == nil && !m.resize.dragging
}

// Prefer the session's current writer over the selection for the next send.
func (m *Model) cardBackend(t *tab) string {
	meta := t.snapshot.Meta
	if meta.ActiveRoute != "" {
		if r, ok := routeByID(m.routeRows(t), meta.ActiveRoute); ok {
			return r.BackendID
		}
	}
	if meta.Source != "" && meta.Source != "mixed" {
		return meta.Source
	}
	r, _ := m.selectedRoute(t)
	return r.BackendID
}

// Working also holds the last completed run while a new send starts.
func (t *tab) runStarted() time.Time {
	if w := t.snapshot.Meta.Working; w.Active {
		return w.Started
	}
	return time.Time{}
}

func (m *Model) sessionRows(s sideChoices, layout render.SidebarLayout) []render.SessionRow {
	hovered := m.cardHoverIndex(layout)
	focused := -1
	if m.sideFocus {
		focused = m.choice - s.newRow() - 1
	}
	now := time.Now()
	rows := make([]render.SessionRow, s.activeCount())
	backends := make(map[string]bool)
	var parked []*daemonScope
	for _, scope := range s.remote {
		if !slices.Contains(parked, scope) {
			parked = append(parked, scope)
		}
	}
	names := m.hostNames(parked, s.activeCount() > len(s.remote))
	for i := range rows {
		projects := m.projects
		var started time.Time
		skew := m.skew
		var title, backend, status, host, cwd string
		t, r := s.activeAt(i)
		if r != nil {
			title = cmp.Or(line(liveTitle(*r)), m.tr("Untitled session", "未命名会话"))
			backend, status, cwd, host = r.Source, "input", r.Cwd, names[m.daemonKey()]
			if r.WorkingStartedAt > 0 {
				started = time.UnixMilli(r.WorkingStartedAt)
			}
		} else if scope := s.remote[t]; scope != nil {
			card := scope.cards[t]
			title, backend, status = card.title, card.backend, card.status
			projects = scope.projects
			cwd, started, skew = t.cwd, card.started, scope.skew
			host = names[scope.key]
			if w := m.watches[scope.key]; w != nil && (w.refused || w.incompatible || w.retry > 0) {
				status = "error" // the marker shows it; the detail line keeps its layout
			}
		} else {
			title, backend, status = m.tabName(t), m.cardBackend(t), m.cardStatus(t)
			cwd, started, host = t.cwd, t.runStarted(), names[m.daemonKey()]
		}
		project := baseName(cwd)
		if j := workspaceProject(projects, cwd); j >= 0 {
			p := projects[j]
			project = cmp.Or(p.Name, baseName(p.Cwd))
		}
		if backend != "" {
			backends[backend] = true
		}
		rows[i] = render.SessionRow{
			Name: title, Host: host, Project: project, Backend: backend, Status: status,
			Selected: t != nil && t == m.cur, Hovered: i == hovered || i == focused,
		}
		if (status == "working" || status == "input") && !started.IsZero() {
			rows[i].Elapsed = max(0, now.Add(skew).Sub(started)).Truncate(time.Second).String()
		}
	}
	for i := range rows {
		switch {
		case len(backends) < 2:
			rows[i].Backend = ""
		case rows[i].Backend == "pi":
			rows[i].Backend = "Pi"
		case rows[i].Backend == "codex":
			rows[i].Backend = "Codex"
		}
	}
	return rows
}

func (m *Model) openTitle(t *tab) string {
	if name := liveTitle(t.meta().SessionInfo); name != "" {
		return name
	}
	for _, live := range m.running {
		if t.logicalID != "" && live.LogicalID == t.logicalID || t.session != "" && t.session == live.Session {
			if name := liveTitle(live); name != "" {
				return name
			}
		}
	}
	if t.snapshot.ItemBase == 0 {
		for _, item := range t.snapshot.Items {
			if item.Role == "user" && item.Text != "" {
				return line(item.Text)
			}
		}
	}
	if t.echo != nil && len(t.snapshot.Items) == 0 {
		return t.echo.text // the first message, while the session is created
	}
	return ""
}

// tabName is a card's title.
func (m *Model) tabName(t *tab) string {
	if title := m.openTitle(t); title != "" {
		return title
	}
	if t.logicalID != "" || t.file != "" {
		index := slices.IndexFunc(m.recent, func(s proto.SessionSummary) bool {
			return (t.logicalID != "" && t.logicalID == s.LogicalID) || (t.logicalID == "" && sameFile(s.File, t.file))
		})
		if index >= 0 {
			if title := summaryText(m.recent[index]); title != "" {
				return title
			}
		}
		if t.listTitle != "" {
			return t.listTitle
		}
		if start := m.recentPages.waitingStart(); start >= 0 && index >= start {
			return m.tr("Loading…", "加载中…")
		}
		if t.logicalID != "" {
			return m.tr("Untitled session", "未命名会话")
		}
		return baseName(t.file)
	}
	return m.tr("New session", "新会话")
}

// cardHoverIndex is the open card under the pointer, or -1.
func (m *Model) cardHoverIndex(layout render.SidebarLayout) int {
	if !m.side.pointerKnown || !m.pointerInteractive() || !m.inSideContent(m.side.pointerX) {
		return -1
	}
	row := m.side.pointerY - layout.OpenStart
	if row >= 0 && row < layout.OpenCount*render.SidebarSessionRows {
		return layout.OpenOffset + row/render.SidebarSessionRows
	}
	return -1
}

// sidebarView renders the sidebar (w×h cells) as rows.
func (m *Model) sidebarView(w, h int) []string {
	ctx, choices := m.sidebarContext(h)
	layout := render.SidebarGeometry(h, ctx)
	m.side.openOffset, m.side.historyOffset = layout.OpenOffset, layout.HistoryOffset
	m.side.pluginOffset = layout.PluginOffset
	start, _ := m.sideContent()
	if ctx.PluginActions && m.side.pointerKnown && m.pluginPointerActive() {
		ctx.PluginHoverX, ctx.PluginHoverY = m.side.pointerX-start, m.side.pointerY
	}
	rows, buttons := render.SidebarRowsWithButtons(m.sessionRows(choices, layout), m.opts.Theme, w, h, ctx)
	for _, btn := range buttons {
		btn.X += start
		m.lay.pluginButtons = append(m.lay.pluginButtons, btn)
	}
	return rows
}

// sidebarClick handles a left click inside the sidebar.
func (m *Model) sidebarClick(x, y int) tea.Cmd {
	ctx, choices := m.sidebarContext(m.height)
	entries := choices.recent
	layout := render.SidebarGeometry(m.height, ctx)
	hovered := m.cardHoverIndex(layout) // hover before the press
	m.sideFocus = false
	if !m.inSideContent(x) {
		return nil
	}
	if m.footerTarget(x, y) == footerDaemon {
		m.openDaemonMenu()
		return nil
	}
	start, width := m.sideContent()
	switch {
	case y == layout.ProjectRow || (y == layout.ProjectRow+1 && ctx.ProjectCwd != ""):
		return m.openProjectPicker()
	case y == layout.NewRow:
		return m.newDraft()
	}
	if row := y - layout.OpenStart; row >= 0 && row < layout.OpenCount*render.SidebarSessionRows {
		i := layout.OpenOffset + row/render.SidebarSessionRows
		cw := width
		if ctx.OpenCount > layout.OpenCount && cw >= 2 {
			cw -= 2
		}
		close := render.ActiveSessionCloseStart(cw, m.opts.Theme.Language)
		if row%render.SidebarSessionRows == 0 && close >= 0 && x-start >= close && x-start < cw-render.ActiveSessionRightPadding && hovered == i {
			t, r := choices.activeAt(i)
			if r != nil {
				rememberClosed(&m.closedLive, liveKey(*r))
				return nil
			}
			return m.closeCard(choices.remote[t], t)
		}
		return m.selectActive(choices, i)
	}
	if row := y - layout.HistoryStart; row >= 0 && row < layout.HistoryCount {
		if i := layout.HistoryOffset + row; i < len(entries) {
			return m.selectEntry(entries[i])
		}
	}
	return nil
}

// sidebarWheel scrolls the list under the pointer.
func (m *Model) sidebarWheel(y, delta int) tea.Cmd {
	ctx, _ := m.sidebarContext(m.height)
	layout := render.SidebarGeometry(m.height, ctx)
	switch {
	case layout.PluginCount > 0 && y >= layout.PluginRow && y < layout.PluginStart+layout.PluginCount:
		m.side.pluginOffset = min(max(0, layout.PluginOffset+delta), layout.PluginTotal-layout.PluginCount)
	case y >= layout.OpenStart && y < layout.OpenStart+layout.OpenCount*render.SidebarSessionRows:
		m.side.openOffset = min(max(0, layout.OpenOffset+delta), max(0, ctx.OpenCount-layout.OpenCount))
	case layout.HistoryCount > 0 && y >= layout.HistoryStart && y < layout.HistoryStart+layout.HistoryCount*render.SidebarHistoryRows:
		m.side.historyOffset = min(max(0, layout.HistoryOffset+delta), max(0, len(ctx.History)-layout.HistoryCount))
		if delta > 0 && len(ctx.History)-layout.HistoryCount-m.side.historyOffset <= 3 {
			return m.moreRecent()
		}
	}
	return nil
}
