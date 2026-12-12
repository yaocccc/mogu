package tui

import (
	"path/filepath"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/threads"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// The sidebar is pi-goui's (render.Sidebar): project header, RECENTS of the
// current project (threaded), + New session, the open-session cards and the
// plan's Todo list. The cards are this client's own tabs; RECENTS rows of
// active sessions have a title sweep or waiting marker. Glue here maps state onto
// render.SidebarContext and resolves pointer/keyboard targets with the same
// geometry.

const (
	pickProject = iota
	pickNew
	pickOpen
	pickRecent
)

// pick is one keyboard-selectable sidebar entry.
type pick struct {
	kind  int
	index int    // into m.listedTabs() or m.sideEntries()
	key   string // stable within kind across sessions.live updates
}

// sideState is the sidebar's presentation state (pointer and scrolling).
type sideState struct {
	pointerKnown       bool
	pointerX, pointerY int // screen cells
	historyOffset      int
	openOffset         int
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
	running := map[string]proto.SessionInfo{}
	for _, s := range m.running {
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
	for _, s := range m.recent {
		key := historyKey(s.LogicalID, s.File)
		if key == "" || seen[key] || m.hidden[s.LogicalID] || running[key].Hidden {
			continue
		}
		seen[key] = true
		e := sideEntry{sum: s}
		if r, ok := running[key]; ok {
			attach(&e, r)
		}
		list = append(list, e)
	}
	for _, s := range m.running {
		key := historyKey(s.LogicalID, s.File)
		if s.Hidden || m.hidden[s.LogicalID] || filepath.Clean(s.Cwd) != filepath.Clean(m.opts.Cwd) || (key != "" && seen[key]) {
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
		e.name = m.entryName(e)
		out = append(out, e)
	}
	return out
}

func (m *Model) entryName(e sideEntry) string {
	if t := m.byFile(e.sum.File); t != nil && t.meta().Name != "" {
		return t.meta().Name
	}
	if live, ok := m.runningInfo(e.session); ok && e.session != "" {
		if name := liveTitle(live); name != "" && (live.Name != "" || e.sum.Name == "") {
			return name
		}
	}
	return m.summaryTitle(e.sum)
}

func liveTitle(s proto.SessionInfo) string {
	for _, text := range []string{s.Name, s.Title} {
		if text != "" && text != "New session" && text != s.LogicalID && text != s.NativeID && text != s.Session {
			return text
		}
	}
	return ""
}

// picks lists keyboard targets in the sidebar's visual order.
func (m *Model) picks() []pick {
	out := []pick{{kind: pickProject}}
	for i, e := range m.sideEntries() {
		key := historyKey(e.sum.LogicalID, e.sum.File)
		if key == "" {
			key = e.session
		}
		out = append(out, pick{kind: pickRecent, index: i, key: key})
	}
	out = append(out, pick{kind: pickNew})
	for i, t := range m.listedTabs() {
		out = append(out, pick{kind: pickOpen, index: i, key: itoa(t.id)})
	}
	return out
}

// Keep Enter aimed at the same target if a live update moves rows while
// the sidebar has focus. If the selected session disappeared, focus New session.
func (m *Model) setSideRunning(live []proto.SessionInfo) {
	var old pick
	if m.sideFocus {
		before := m.picks()
		old = before[min(max(0, m.choice), len(before)-1)]
	}
	m.running = live
	if !m.sideFocus {
		return
	}
	ps := m.picks()
	m.choice = slices.IndexFunc(ps, func(p pick) bool { return p.kind == old.kind && p.key == old.key })
	if m.choice < 0 {
		m.choice = max(0, slices.IndexFunc(ps, func(p pick) bool { return p.kind == pickNew }))
	}
}

func (m *Model) activeChoice() int {
	list := m.listedTabs()
	for i, p := range m.picks() {
		if p.kind == pickOpen && list[p.index] == m.cur {
			return i
		}
	}
	return slices.IndexFunc(m.picks(), func(p pick) bool { return p.kind == pickNew })
}

func (m *Model) moveChoice(d int) {
	m.choice = min(max(0, m.choice+d), len(m.picks())-1)
}

func (m *Model) choiceTarget() (target, bool) {
	ps := m.picks()
	if m.choice < 0 || m.choice >= len(ps) {
		return target{}, false
	}
	switch p := ps[m.choice]; p.kind {
	case pickOpen:
		t := m.listedTabs()[p.index]
		file := t.meta().File
		if file == "" {
			file = t.file
		}
		return target{nativeDelete: t.meta().NativeDelete, deleteAll: t.meta().DeleteAll, logicalID: t.logicalID, session: t.session, file: file, title: t.meta().Title}, true
	case pickRecent:
		e := m.sideEntries()[p.index]
		return target{nativeDelete: e.sum.NativeDelete, deleteAll: e.sum.DeleteAll, logicalID: e.sum.LogicalID, session: e.session, file: e.sum.File, title: e.name}, true
	}
	return target{}, false
}

func (m *Model) selectEntry(e sideEntry) tea.Cmd {
	return m.openRecent(recentTarget{logicalID: e.sum.LogicalID, file: e.sum.File, session: e.session, cwd: e.sum.Cwd})
}

func (m *Model) activateChoice() tea.Cmd {
	ps := m.picks()
	m.choice = min(max(0, m.choice), len(ps)-1)
	m.sideFocus = false
	switch p := ps[m.choice]; p.kind {
	case pickProject:
		return m.openProjectPicker()
	case pickNew:
		return m.newDraft()
	case pickOpen:
		return m.activate(m.listedTabs()[p.index])
	default:
		return m.selectEntry(m.sideEntries()[p.index])
	}
}

func (m *Model) sidebarKey(ch string) tea.Cmd {
	match := func(a string) bool { return m.opts.Keys.Match(a, ch) }
	switch {
	case match("tui.select.cancel") || match("mogu.sidebar.focus"):
		m.sideFocus = false
	case match("tui.select.up"):
		m.moveChoice(-1)
	case match("tui.select.down"):
		m.moveChoice(1)
	case match("tui.select.pageUp"):
		m.moveChoice(-10)
	case match("tui.select.pageDown"):
		m.moveChoice(10)
	case match("tui.select.confirm"):
		return m.activateChoice()
	case match("mogu.session.rename") || match("app.session.rename"):
		if tg, ok := m.choiceTarget(); ok {
			return m.askRename(tg)
		}
	case match("mogu.session.delete") || match("app.session.delete"):
		if tg, ok := m.choiceTarget(); ok {
			return m.askDelete(tg)
		}
	}
	return nil
}

// cardStatus maps a tab to pi-goui's card states.
func (m *Model) cardStatus(t *tab) string {
	meta := t.meta()
	switch {
	case t.ready && (meta.Phase == proto.PhaseFailed || meta.Status == proto.StatusError):
		return "error"
	case t.ready && meta.Status == proto.StatusWaiting:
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
	if m.sideLeft() || m.lay.fullSide {
		return 0
	}
	return m.width - m.lay.sideW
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

// visiblePlan applies pi-goui's plan expiry: a fully completed plan hides
// five seconds after it was first seen, until the plan changes.
func (m *Model) visiblePlan(t *tab) []view.PlanStep {
	if !t.ready || len(t.meta().Plan) == 0 {
		return nil
	}
	if t.planHidden && t.planKey == planKey(t.meta().Plan) {
		return nil
	}
	return t.meta().Plan
}

// sidebarContext builds the render context for a sidebar of height h.
func (m *Model) sidebarContext(h int) (render.SidebarContext, []sideEntry) {
	t := m.current()
	ctx := render.SidebarContext{
		OnLeft: m.sideLeft() || m.lay.fullSide, Home: m.info.Home,
		OpenCount: len(m.listedTabs()), OpenOffset: m.side.openOffset,
		HistoryOffset: m.side.historyOffset, TodoFrame: m.frame,
		Usage: m.displayQuota(), Connected: m.conn != nil, DaemonName: m.daemonName(),
	}
	if m.projectsKnown {
		ctx.ProjectCount = len(m.projects)
		if i := m.projectIndex(); i >= 0 {
			ctx.ProjectName, ctx.ProjectCwd = m.projects[i].Name, m.projects[i].Cwd
		}
	} else {
		ctx.ProjectName, ctx.ProjectCwd, ctx.ProjectCount = baseName(m.opts.Cwd), m.opts.Cwd, len(m.dirs)
	}
	entries := m.sideEntries()
	for _, e := range entries {
		ctx.History = append(ctx.History, e.name)
		ctx.HistoryDepth = append(ctx.HistoryDepth, e.depth)
		ctx.HistoryStatus = append(ctx.HistoryStatus, e.status)
	}
	if plan := m.visiblePlan(t); len(plan) > 0 {
		ctx.Todo = plan
		ctx.TodoScroll = t.todoScroll
	}
	layout := render.SidebarGeometry(h, ctx)
	// Keep the keyboard selection visible and highlighted.
	if m.sideFocus {
		ps := m.picks()
		if m.choice >= 0 && m.choice < len(ps) {
			switch p := ps[m.choice]; p.kind {
			case pickProject:
				ctx.FocusRow = layout.ProjectRow + 1
			case pickNew:
				if layout.NewRow >= 0 {
					ctx.FocusRow = layout.NewRow + 1
				}
			case pickRecent:
				if layout.HistoryCount > 0 {
					off := min(p.index, max(layout.HistoryOffset, p.index-layout.HistoryCount+1))
					m.side.historyOffset, ctx.HistoryOffset = off, off
				}
				ctx.HistoryHovered = make([]bool, len(entries))
				ctx.HistoryHovered[p.index] = true
			case pickOpen:
				if layout.OpenCount > 0 {
					off := min(p.index, max(layout.OpenOffset, p.index-layout.OpenCount+1))
					m.side.openOffset, ctx.OpenOffset = off, off
				}
			}
			layout = render.SidebarGeometry(h, ctx)
		}
		return ctx, entries
	}
	if !m.side.pointerKnown || !m.pointerInteractive() {
		return ctx, entries
	}
	x, y := m.side.pointerX, m.side.pointerY
	ctx.TodoHovered = m.planHoverIndex(ctx, layout, x, y) + 1
	if m.inSideContent(x) && y < h {
		if y == layout.NewRow {
			ctx.NewHover = render.SidebarNewChat // Mogu has no "more" menu
		}
		if row := y - layout.HistoryStart; row >= 0 && row < layout.HistoryCount*render.SidebarHistoryRows {
			ctx.HistoryHovered = make([]bool, len(entries))
			ctx.HistoryHovered[layout.HistoryOffset+row/render.SidebarHistoryRows] = true
		}
	}
	return ctx, entries
}

// pointerInteractive is false while a popup or project dialog owns the
// screen.
func (m *Model) pointerInteractive() bool {
	return len(m.modals) == 0 && !m.sideFocus && m.picker == nil && m.form == nil && !m.resize.dragging
}

// sessionRows builds the open-session cards: this client's listed tabs.
func (m *Model) sessionRows(ctx render.SidebarContext, layout render.SidebarLayout) []render.SessionRow {
	hovered := m.cardHoverIndex(layout)
	focused := -1
	if m.sideFocus {
		ps := m.picks()
		if m.choice >= 0 && m.choice < len(ps) && ps[m.choice].kind == pickOpen {
			focused = ps[m.choice].index
		}
	}
	list := m.listedTabs()
	rows := make([]render.SessionRow, len(list))
	for i, t := range list {
		rows[i] = render.SessionRow{ID: itoa(i + 1), Name: m.tabName(t), Project: baseName(t.cwd), Status: m.cardStatus(t), Selected: t == m.cur, Hovered: i == hovered || i == focused}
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
		if i := slices.IndexFunc(m.recent, func(s proto.SessionSummary) bool {
			return (t.logicalID != "" && t.logicalID == s.LogicalID) || (t.logicalID == "" && sameFile(s.File, t.file))
		}); i >= 0 {
			if text := summaryText(m.recent[i]); text != "" {
				return text
			}
		}
		if t.listTitle != "" {
			return t.listTitle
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
	ctx, _ := m.sidebarContext(h)
	layout := render.SidebarGeometry(h, ctx)
	m.side.openOffset, m.side.historyOffset = layout.OpenOffset, layout.HistoryOffset
	return splitRows(render.Sidebar(m.sessionRows(ctx, layout), m.opts.Theme, w, h, ctx), h)
}

// sidebarClick handles a left click inside the sidebar.
func (m *Model) sidebarClick(x, y int) tea.Cmd {
	ctx, entries := m.sidebarContext(m.height)
	layout := render.SidebarGeometry(m.height, ctx)
	hovered := m.cardHoverIndex(layout) // hover before the press
	m.sideFocus = false
	if !m.inSideContent(x) {
		return nil
	}
	if cmd, ok := m.footerButtonClick(x, y); ok {
		return cmd
	}
	start, width := m.sideContent()
	switch {
	case y == layout.ProjectRow || (y == layout.ProjectRow+1 && ctx.ProjectCwd != ""):
		return m.openProjectPicker()
	case y == layout.NewRow:
		return m.newDraft()
	}
	if row := y - layout.OpenStart; row >= 0 && row < layout.OpenCount*render.SidebarSessionRows {
		list := m.listedTabs()
		i := layout.OpenOffset + row/render.SidebarSessionRows
		if i >= len(list) {
			return nil
		}
		cw := width
		if len(list) > layout.OpenCount && cw >= 2 {
			cw -= 2
		}
		close := render.ActiveSessionCloseStart(cw, m.opts.Theme.Language)
		if row%render.SidebarSessionRows == 0 && close >= 0 && x-start >= close && x-start < cw && hovered == i {
			return m.requestClose(list[i])
		}
		return m.activate(list[i])
	}
	if row := y - layout.HistoryStart; row >= 0 && row < layout.HistoryCount {
		if i := layout.HistoryOffset + row; i < len(entries) {
			return m.selectEntry(entries[i])
		}
	}
	return nil
}

// sidebarWheel scrolls the list under the pointer.
func (m *Model) sidebarWheel(y, delta int) {
	t := m.current()
	ctx, entries := m.sidebarContext(m.height)
	layout := render.SidebarGeometry(m.height, ctx)
	switch {
	case layout.TodoCount > 0 && y >= layout.TodoRow && y < layout.TodoStart+layout.TodoCount:
		offset := min(max(0, layout.TodoOffset+delta), max(0, len(ctx.Todo)-layout.TodoCount))
		t.todoScroll = max(0, len(ctx.Todo)-layout.TodoCount-offset)
	case y >= layout.OpenStart && y < layout.OpenStart+layout.OpenCount*render.SidebarSessionRows:
		m.side.openOffset = min(max(0, layout.OpenOffset+delta), max(0, len(m.listedTabs())-layout.OpenCount))
	case layout.HistoryCount > 0 && y >= layout.HistoryRow && y < layout.HistoryStart+layout.HistoryCount*render.SidebarHistoryRows:
		m.side.historyOffset = min(max(0, layout.HistoryOffset+delta), max(0, len(entries)-layout.HistoryCount))
	}
}
