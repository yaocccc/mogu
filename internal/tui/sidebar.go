package tui

import (
	"cmp"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// sideState is the sidebar's presentation state (pointer and scrolling).
type sideState struct {
	pointerKnown       bool
	pointerX, pointerY int // screen cells
	menuInset          int // trigger column counted from the last sidebar content cell
	historyOffset      int
	folded             map[string]bool
	pluginOffset       int
	tooltip            *sidebarTooltip
}

// sideEntry merges a durable session with its live metadata, if available.
type sideEntry struct {
	sum              proto.SessionSummary
	session          string // running handle, if any
	status           string // activity or completion marker
	backend          string // owning backend instance ID on this daemon
	name             string
	workingStartedAt int64
}

func sessionOwnerBackend(source, backendID string) string {
	if source != "" && source != "mixed" {
		return source
	}
	if backendID != "" && backendID != "mixed" {
		return backendID
	}
	return ""
}

func (s *daemonScope) backendIdentity(id string) view.BackendIdentity {
	if s == nil || id == "" || id == "mixed" {
		return view.BackendIdentity{}
	}
	return s.info.Backends[id]
}

func (s *daemonScope) backendShort(id string) string {
	return line(s.backendIdentity(id).Short)
}

func runningStatus(s proto.SessionInfo) string {
	switch {
	case s.Status == proto.StatusWaiting:
		return "input"
	case s.Status == proto.StatusWorking || s.Phase == proto.PhaseStarting:
		return "working"
	}
	return ""
}

// Archiving hides activity, not a request that needs the user's answer.
func sidebarStatus(s proto.SessionInfo) string {
	if s.Hidden && (s.DelegatedBy == "" || s.Status != proto.StatusWaiting) {
		return ""
	}
	return runningStatus(s)
}

func liveTitle(s proto.SessionInfo) string {
	return line(s.Title)
}

const (
	sideDaemon = iota
	sideSearch
	sideNew
	sideList
)

func (s sideChoices) last() int { return sideList + len(s.items) - 1 }

// The spacer always has a selectable row on either side.
func (s sideChoices) skipSpacer(choice, delta int) int {
	if choice >= sideList && s.items[choice-sideList].row.Kind == "spacer" {
		if delta < 0 {
			return choice - 1
		}
		return choice + 1
	}
	return choice
}

func (s sideChoices) rows() []render.SessionRow {
	rows := make([]render.SessionRow, len(s.items))
	for i, item := range s.items {
		rows[i] = item.row
	}
	return rows
}

func (i sideItem) same(j sideItem) bool {
	if i.row.Kind != j.row.Kind {
		return false
	}
	if i.row.Kind != "" {
		return i.section == j.section && i.group.key == j.group.key
	}
	if i.scope.key != j.scope.key {
		return false
	}
	a, b := i.entry, j.entry
	if a.sum.LogicalID != "" && b.sum.LogicalID != "" {
		return a.sum.LogicalID == b.sum.LogicalID
	}
	if i.tab != nil && j.tab != nil {
		return i.tab == j.tab
	}
	return sameFile(a.sum.File, b.sum.File) || a.session != "" && a.session == b.session
}

func (m *Model) updateSideChoices(update func()) {
	defer m.restoreSideFocus()()
	update()
}

// Capture selection before applying a live patch, page or subscription.
func (m *Model) restoreSideFocus() func() {
	if !m.sideFocus || m.choice < sideList {
		return func() {}
	}
	before := m.sideChoices()
	n := min(m.choice, before.last()) - sideList
	item := before.items[n]
	return func() {
		after := m.sideChoices()
		// Keep the first newly revealed row under the paging control.
		if item.row.Kind == "pager" && len(after.items) > len(before.items) && after.items[n].listed && after.items[n].group.key == item.group.key {
			m.choice = sideList + n
			return
		}
		m.choice = sideNew
		if at := slices.IndexFunc(after.items, item.same); at >= 0 {
			m.choice = sideList + at
		}
	}
}

func (m *Model) activeChoice() int {
	for n, i := range m.sideChoices().items {
		if i.row.Selected {
			return sideList + n
		}
	}
	return sideNew
}

func (m *Model) pageSide(item sideItem, action string) tea.Cmd {
	if item.row.Busy {
		return nil
	}
	p, rows := m.sidebarRecent()
	g := item.group
	if g.key != "" {
		p = m.sidebarScope().groupPager(g)
	}
	if action == "more" {
		p.expanded = true
		if item.preview {
			return nil
		}
		if g.key != "" {
			return m.moreGroup(g)
		}
		return m.moreRecent()
	}
	if g.key != "" {
		m.lessGroup(g)
	} else {
		p.expanded = false
		if len(p.pages) > 1 {
			p.next = p.pages[1].cursor
			*rows = slices.Delete(*rows, p.pages[1].start, len(*rows))
			p.pages = slices.Delete(p.pages, 1, len(p.pages))
		}
		m.side.historyOffset = 0
	}
	items := m.sideChoices().items
	for n, i := range items {
		if g.key != "" && i.group.key == g.key || g.key == "" && i.section == "idle" {
			m.choice = sideList + n
			if g.key == "" && n+1 < len(items) {
				m.choice++
			}
			break
		}
	}
	return nil
}

func (m *Model) selectSide(i sideItem) tea.Cmd {
	if i.hidden {
		return m.openSideTarget(i.scope, recentTarget{logicalID: i.waitingChild, delegatedBy: i.entry.sum.LogicalID})
	}
	if i.tab != nil && (i.scope != &m.daemonScope || i.tab.summary == nil) {
		return m.activateCard(i.scope, i.tab)
	}
	e := i.entry
	target := recentTarget{logicalID: e.sum.LogicalID, file: e.sum.File, session: e.session, cwd: e.sum.Cwd, source: e.backend}
	return m.openSideTarget(i.scope, target)
}

func (m *Model) openSideTarget(scope *daemonScope, target recentTarget) tea.Cmd {
	if scope == &m.daemonScope {
		return m.openRecent(target)
	}
	if scope != m.workspace {
		// A parent with only delegated work may have no parked tab.
		cmd := m.followChat(scope.item())
		if m.daemonKey() == scope.key && target.logicalID != "" {
			m.afterConnect = func() tea.Cmd { return m.openRecent(target) }
		}
		return cmd
	}
	// A parked workspace may have restarted. Re-resolve durable identities;
	// never send a handle to another daemon process.
	if target.logicalID != "" {
		target.session = ""
	}
	return m.inWorkspace(true, func() tea.Cmd {
		info := scope.info
		if target.session != "" && (info.StartedAt == 0 || m.info.PID != info.PID || m.info.StartedAt != info.StartedAt) {
			return m.warn(m.tr("Session no longer available", "会话已不可用"))
		}
		return m.openRecent(target)
	})
}

func (m *Model) editSide(i sideItem, edit func(target) tea.Cmd) tea.Cmd {
	e := i.entry
	if i.hidden {
		return nil
	}
	if i.scope == &m.daemonScope {
		return edit(summaryTarget(e.sum, e.session, e.name))
	}
	if i.scope == m.workspace && (e.sum.LogicalID != "" || e.sum.File != "") {
		return m.inWorkspace(true, func() tea.Cmd { return edit(summaryTarget(e.sum, "", e.name)) })
	}
	return m.notice(m.tr("Open this session first to rename or delete it", "请先打开该会话再改名或删除"))
}

// Pointer and keyboard actions have exactly the same dispatch and ownership.
func (m *Model) runSide(s sideChoices, choice int, action string) tea.Cmd {
	if action != "more" {
		m.choice = choice
	}
	switch choice {
	case sideDaemon:
		m.openDaemonMenu()
		return nil
	case sideSearch:
		return m.openResume(true)
	case sideNew:
		return m.newDraft()
	}
	i := s.items[choice-sideList]
	switch action {
	case "child":
		return m.openSideTarget(i.scope, recentTarget{logicalID: i.waitingChild, delegatedBy: i.entry.sum.LogicalID})
	case "group":
		return m.openSidebarGrouping()
	case "add":
		if i.row.Kind == "project" {
			return m.sidebarProjectDraft(i.group)
		}
		return m.addSidebarProject()
	case "actions":
		return m.sidebarProjectActions(i.group)
	case "more", "less":
		return m.pageSide(i, action)
	}
	switch i.row.Kind {
	case "heading":
		if m.side.folded == nil {
			m.side.folded = map[string]bool{}
		}
		m.side.folded[i.section] = i.row.Expanded
	case "project":
		return m.toggleSidebarGroup(i.group)
	case "":
		return m.selectSide(i)
	}
	return nil
}

func (m *Model) sidebarKey(ch string) tea.Cmd {
	match := m.opts.Keys.Matcher(ch)
	if match("tui.select.cancel") || match("mogu.sidebar.focus") {
		m.sideFocus = false
		return nil
	}
	s := m.sideChoices()
	if delta := selectionDelta(match, 10); delta != 0 {
		last := s.last()
		if delta > 1 && m.choice < last && s.items[len(s.items)-1].row.Kind == "pager" {
			last--
		}
		m.choice = s.skipSpacer(min(max(0, m.choice+delta), last), delta)
		return nil
	}
	if match("app.session.resume") {
		return m.runSide(s, sideSearch, "")
	}
	m.choice = min(max(0, m.choice), s.last())
	confirm := match("tui.select.confirm")
	if m.choice < sideList {
		if confirm {
			return m.runSide(s, m.choice, "")
		}
		return nil
	}
	i := s.items[m.choice-sideList]
	r := i.row
	switch {
	case ch == "right" && i.waitingChild != "":
		return m.runSide(s, m.choice, "child")
	case ch == "g" && r.Grouping, (ch == "right" || ch == "m") && r.Actions:
		_, inner := m.sideContent()
		m.side.menuInset = render.SidebarMenuInset(r, inner)
		return m.runSide(s, m.choice, render.Variant(r.Grouping, "group", "actions"))
	case (ch == "+" || ch == "n") && r.Add:
		return m.runSide(s, m.choice, "add")
	case r.Kind == "pager":
		if (ch == "left" || confirm && r.Pager&render.HistoryMore == 0) && r.Pager&render.HistoryLess != 0 {
			return m.runSide(s, m.choice, "less")
		}
		if (confirm || ch == "right") && r.Pager&render.HistoryMore != 0 {
			return m.runSide(s, m.choice, "more")
		}
	case confirm:
		return m.runSide(s, m.choice, "")
	case r.Kind == "" && match("mogu.session.rename"):
		return m.editSide(i, m.askRename)
	case r.Kind == "" && (match("mogu.session.delete") || match("app.session.delete")):
		return m.editSide(i, m.askDelete)
	}
	return nil
}

// A submit reply can release the editor before the first working patch.
func (t *tab) pendingFirstSendAt() int64 {
	if t == nil || len(t.echoes) == 0 {
		return 0
	}
	first := t.echoes[0]
	if operationUnknown(t.operations[first.op]) {
		return 0
	}
	return first.firstSendAt
}

// cardStatus maps a tab to its sidebar status.
func (m *Model) cardStatus(t *tab) string {
	meta := t.meta()
	switch {
	case t.ready && (meta.Phase == proto.PhaseFailed || meta.Status == proto.StatusError):
		return "error"
	case t.ready && (meta.Status == proto.StatusWaiting || len(meta.Dialogs) > 0):
		return "input"
	case t.sending || t.creating || t.pendingFirstSendAt() != 0,
		t.ready && (meta.Status == proto.StatusWorking || meta.Working.Active || meta.Phase == proto.PhaseStarting):
		return "working"
	case t.unread:
		return "done"
	}
	return "idle"
}

// sideContent returns the screen bounds of the sidebar's content cells.
func (m *Model) sideContent() (start, width int) {
	return render.SidebarContentBounds(m.lay.sideW)
}

func (m *Model) inSide(x int) bool {
	return x >= 0 && x < m.lay.sideW
}

func (m *Model) inSideContent(x int) bool {
	s, w := m.sideContent()
	return m.lay.sideW > 0 && x >= s && x < s+w
}

func (m *Model) recentAge(now time.Time, modified int64) string {
	if modified <= 0 {
		return ""
	}
	minutes := max(0, int(now.Sub(time.UnixMilli(modified)).Minutes()))
	switch {
	case minutes >= 1440:
		return strconv.Itoa(minutes/1440) + "d"
	case minutes >= 60:
		return strconv.Itoa(minutes/60) + "h"
	case minutes > 0:
		return strconv.Itoa(minutes) + "m"
	default:
		return m.tr("now", "刚刚")
	}
}

func (m *Model) sidebarContext(h int) (render.SidebarContext, sideChoices) {
	s := m.sideChoices()
	ws := m.sidebarScope()
	ctx := render.SidebarContext{
		NewKey:        m.keyLabel("app.session.new"),
		NewSelected:   s.draft != nil && m.cur == s.draft,
		Draft:         s.draft != nil && s.draft.hasDraft(),
		RowCount:      len(s.items),
		HistoryOffset: m.side.historyOffset, Frame: m.frame,
		Connected: m.workspaceOnline(), DaemonName: m.hostLabel(ws.key, ws.url, ws.info.Hostname, ws.local),
	}
	if m.workspace != nil || m.conn != nil {
		ctx.Plugins = m.visibleSidebarCards(ws.info.PluginSidebar)
		ctx.PluginState = m.pluginState()
		ctx.PluginTime = time.Now().Add(ws.skew)
		ctx.PluginScroll = m.side.pluginOffset
		_, ctx.Usage = m.footerMeters()
		if f := m.pluginFooter(); f != nil {
			if f.Variant == "minimal" && len(ctx.Usage) > 0 {
				if len(ctx.Usage) > 1 {
					ctx.Usage[0].More = len(ctx.Usage) - 1
					ctx.Usage = ctx.Usage[:1]
				}
				ctx.Usage[0].Short = ""
			}
			ctx.UsageMore = f.Popover != "none" && len(m.footerDetails()) > 0
		}
	}
	start, inner := m.sideContent()
	ctx.LayoutPlugins(inner, h, m.opts.Theme)
	l := render.SidebarGeometry(h, ctx)
	if m.sideFocus {
		switch m.choice {
		case sideDaemon:
			ctx.DaemonHover = true
		case sideSearch:
			ctx.ResumeHover = true
		case sideNew:
			ctx.FocusRow = l.NewRow + 1
		default:
			n := m.choice - sideList
			if n >= 0 && n < len(s.items) && l.HistoryCount > 0 {
				ctx.HistoryOffset = min(n, max(l.HistoryOffset, n-l.HistoryCount+1))
				m.side.historyOffset = ctx.HistoryOffset
				l.HistoryOffset = ctx.HistoryOffset
				ctx.FocusRow = l.HistoryStart + n - l.HistoryOffset + 1
			}
		}
	}

	// A full-screen sidebar always has keyboard focus. Its buttons still
	// follow the pointer, independently of the focused row.
	if m.side.pointerKnown && !m.hasOverlay() && !m.resize.dragging && !m.usageHover.shown {
		x, y := m.side.pointerX, m.side.pointerY
		choice, action := m.sideHit(s, l, x, y)
		switch choice {
		case sideDaemon:
			ctx.DaemonHover = true
		case sideSearch:
			ctx.ResumeHover = true
		case sideNew:
			ctx.NewHover = true
		case -1:
			ctx.SettingsHover = y == l.UsageRow && render.SidebarFooterCellsFor(inner, ctx).Settings.Contains(x-start)
		default:
			row := &s.items[choice-sideList].row
			row.Hovered = true
			switch action {
			case "more":
				row.Hover = render.HistoryMore
			case "less":
				row.Hover = render.HistoryLess
			}
		}
	}
	return ctx, s
}

func (m *Model) sideHit(s sideChoices, l render.SidebarLayout, x, y int) (int, string) {
	start, inner := m.sideContent()
	cx := x - start
	if y < 0 || cx < -1 || cx >= inner {
		return -1, ""
	}
	switch {
	case y == l.DaemonRow && cx >= 0:
		if cx >= render.SidebarSearchStart(inner) {
			return sideSearch, ""
		}
		return sideDaemon, ""
	case l.NewHit(y):
		return sideNew, ""
	}
	n := y - l.HistoryStart
	if n < 0 || n >= l.HistoryCount {
		return -1, ""
	}
	n += l.HistoryOffset
	row := s.items[n].row
	action := render.SidebarRowActionAt(row, inner, cx)
	if row.Kind == "spacer" || row.Kind == "notice" || row.Kind == "pager" && action == "" || cx < 0 && row.Kind != "heading" && row.Kind != "project" {
		return -1, ""
	}
	return sideList + n, action
}

// pointerInteractive is false while a popup or project dialog owns the
// screen.
func (m *Model) pointerInteractive() bool {
	return !m.hasOverlay() && !m.sideFocus && !m.resize.dragging
}

// Resolve the session's owning backend instance, never from the current model provider.
func (m *Model) cardBackend(t *tab) string {
	meta := t.snapshot.Meta
	if b := sessionOwnerBackend(meta.Source, meta.BackendID); b != "" {
		return b
	}
	if t.summary != nil {
		if b := sessionOwnerBackend(t.summary.Source, t.summary.BackendID); b != "" {
			return b
		}
	}
	if b := sessionOwnerBackend(t.source, ""); b != "" {
		return b
	}
	for i := range m.running {
		r := &m.running[i]
		if t.matchesLive(*r) {
			if b := sessionOwnerBackend(r.Source, r.BackendID); b != "" {
				return b
			}
		}
	}
	if meta.ActiveRoute != "" {
		if r, ok := routeByID(m.catalogRows(t), meta.ActiveRoute); ok {
			return r.BackendID
		}
	}
	if t.logicalID == "" && t.file == "" && t.session == "" {
		r, _ := m.nextRoute(t)
		return r.BackendID
	}
	return ""
}

// Tooltips may use a catalog label when the daemon omits the backend name.
func (m *Model) cardBackendLabel(t *tab, id string) string {
	if id == "" {
		return ""
	}
	if name := line(m.daemonScope.backendIdentity(id).Name); name != "" {
		return name
	}
	for _, route := range m.catalogRows(t) {
		if route.BackendID == id {
			return backendName(route)
		}
	}
	return line(id)
}

// Working also holds the last completed run while a new send starts.
func (t *tab) runStarted() time.Time {
	if w := t.snapshot.Meta.Working; w.Active {
		return w.Started
	}
	return time.Time{}
}

func (s *daemonScope) cardProjectCwd(t *tab) string {
	if t.summary != nil && t.summary.ProjectCwd != "" {
		return t.summary.ProjectCwd
	}
	if root := cmp.Or(t.projectCwd, t.snapshot.Meta.ProjectCwd); root != "" {
		return root
	}
	// A tab can temporarily lack a snapshot while opening or reconnecting.
	for i := range s.running {
		r := &s.running[i]
		if r.ProjectCwd != "" && t.matchesLive(*r) {
			return r.ProjectCwd
		}
	}
	for i := range s.recent {
		r := &s.recent[i]
		if r.ProjectCwd != "" && t.matchesLive(proto.SessionInfo{LogicalID: r.LogicalID, File: r.File}) {
			return r.ProjectCwd
		}
	}
	return ""
}

func (t *tab) matchesLive(r proto.SessionInfo) bool {
	if t.logicalID != "" && r.LogicalID != "" {
		return t.logicalID == r.LogicalID
	}
	return t.session != "" && r.Session == t.session || sameFile(t.file, r.File)
}

func (s *daemonScope) openTitle(t *tab) titleSource {
	meta := t.meta().SessionInfo
	title := titleSource{liveTitle(meta), meta.IndexName != ""}
	if s.cards != nil {
		// mergeLive already matched watched cards across daemon restarts.
		return t.listTitle.or(title)
	}
	for _, live := range s.running {
		if t.matchesLive(live) {
			return title.or(titleSource{liveTitle(live), live.IndexName != ""})
		}
	}
	if t.session == "" && t.listTitle.indexed {
		return t.listTitle // a lookup while reopening supersedes the old snapshot
	}
	return title
}

func (m *Model) tabName(t *tab) string {
	return m.scopeTabName(&m.daemonScope, t, nil)
}

// Both the header and sidebar read the same tab, in its own daemon scope.
func (m *Model) scopeTabName(s *daemonScope, t *tab, row *proto.SessionSummary) string {
	title := s.openTitle(t)
	index := -1
	if row == nil && (t.logicalID != "" || t.file != "") {
		index = slices.IndexFunc(s.recent, func(h proto.SessionSummary) bool {
			return t.logicalID != "" && t.logicalID == h.LogicalID || t.logicalID == "" && sameFile(h.File, t.file)
		})
		if index >= 0 {
			row = &s.recent[index]
		}
	}
	if row != nil {
		title = title.or(titleSource{summaryText(*row), row.IndexName != ""})
	}
	if text := title.or(t.listTitle).text; text != "" {
		return text
	}
	if len(t.echoes) > 0 && len(t.snapshot.Items) == 0 {
		return view.MessageTitle(line(t.echoes[0].text))
	}
	if start := s.recentPages.waitingStart(); start >= 0 && index >= start {
		return m.tr("Loading…", "加载中…")
	}
	if t.logicalID != "" {
		return m.tr("Untitled session", "未命名会话")
	}
	if t.file != "" {
		return baseName(t.file)
	}
	return m.tr("New session", "新会话")
}

func (m *Model) sidebarLayout(h int) (render.SidebarContext, sideChoices, render.SidebarLayout) {
	ctx, choices := m.sidebarContext(h)
	return ctx, choices, render.SidebarGeometry(h, ctx)
}

// sidebarView renders the sidebar (w×h cells) as rows.
func (m *Model) sidebarView(w, h int) []string {
	ctx, choices, layout := m.sidebarLayout(h)
	m.lay.sideMenuRow = layout.HistoryStart // the grouping button is on the first heading
	if d := m.picker; d != nil && d.actionsOnly {
		root := filepath.Clean(m.projects[d.more].Cwd)
		n := slices.IndexFunc(choices.items, func(i sideItem) bool {
			return i.row.Kind == "project" && i.group.root == root
		})
		m.lay.sideMenuRow = layout.HistoryStart + n - layout.HistoryOffset
		if n >= layout.HistoryOffset && n < layout.HistoryOffset+layout.HistoryCount {
			ctx.FocusRow = m.lay.sideMenuRow + 1
		}
	}
	m.side.historyOffset = layout.HistoryOffset
	m.side.pluginOffset = layout.PluginOffset
	m.lay.sideTimer = ctx.PluginTimerVisible(layout.PluginOffset, layout.PluginCount)
	start, _ := m.sideContent()
	if ctx.PluginState != nil && m.side.pointerKnown && m.pluginPointerActive() {
		ctx.PluginHoverX, ctx.PluginHoverY = m.side.pointerX-start, m.side.pointerY
	}
	rows, buttons := render.SidebarRowsWithButtons(choices.rows(), m.opts.Theme, w, h, ctx)
	for _, btn := range buttons {
		btn.X += start
		m.lay.pluginButtons = append(m.lay.pluginButtons, btn)
	}
	return rows
}

func (m *Model) sidebarClick(x, y int) tea.Cmd {
	ctx, s, l := m.sidebarLayout(m.height)
	if m.footerTargetIn(ctx, l, x, y) == footerSettings {
		return m.openSettings("")
	}
	choice, action := m.sideHit(s, l, x, y)
	if choice < 0 {
		return nil
	}
	if action == "actions" || action == "group" {
		// Keep the click relative to the button, independent of later pointer motion.
		start, inner := m.sideContent()
		m.side.menuInset = start + inner - 1 - x
	}
	return m.runSide(s, choice, action)
}

func (m *Model) sidebarWheel(y, delta int) tea.Cmd {
	_, s, l := m.sidebarLayout(m.height)
	switch {
	case l.PluginCount > 0 && y >= l.PluginRow && y < l.PluginStart+l.PluginCount:
		m.side.pluginOffset = min(max(0, l.PluginOffset+delta), l.PluginTotal-l.PluginCount)
	case y >= l.HistoryStart && y < l.HistoryStart+l.HistoryCount:
		m.side.historyOffset = min(max(0, l.HistoryOffset+delta), l.HistoryTotal-l.HistoryCount)
		if m.sideFocus && m.choice >= sideList {
			first := sideList + m.side.historyOffset
			m.choice = s.skipSpacer(min(max(first, m.choice), first+l.HistoryCount-1), delta)
		}
	}
	return nil
}
