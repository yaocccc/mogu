package tui

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/threads"
	"github.com/yaocccc/mogu/internal/view"
)

// The sidebar shows the project header, New session and Home,
// open-session cards, threaded RECENTS for the current project and the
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
	cache              sideLayoutCache
}

type sideLayoutKey struct {
	h, inner         int
	theme            config.Theme
	ws               *daemonScope
	cur              *tab
	home             bool
	draft            *tab
	draftHasText     bool
	sideFocus        bool
	choice           int
	openOffset       int
	historyOffset    int
	pluginOffset     int
	connected        bool
	online           bool
	daemonName       string
	homeDir          string
	newKey           string
	homeKey          string
	resumeKey        string
	second           int64
	recentLen        int
	runningLen       int
	tabsLen          int
	summariesLen     int
	parkedLen        int
	hiddenLen        int
	projectsLen      int
	projectsKnown    bool
	selected         proto.ProjectRef
	cwd              string
	dirsLen          int
	expanded         bool
	recentBusy       bool
	recentNext       string
	recentWaiting    int
	pluginsLen       int
	footer           *view.PluginFooter
	footerVariant    string
	footerPopover    string
	footerMetersLen  int
	footerDetailsLen int
	pluginState      *render.DisplayState
	pluginStateFolds int
	pluginStateTabs  int
}

type sideLayoutCache struct {
	valid          bool
	keepAcrossView bool
	key            sideLayoutKey
	ctx            render.SidebarContext
	choices        sideChoices
	layout         render.SidebarLayout
}

func (m *Model) invalidateSidebar() {
	m.side.cache.valid = false
	m.side.cache.keepAcrossView = false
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

func cleanFilePath(file string) string {
	if file == "" || file[0] == '.' || file[len(file)-1] == '/' ||
		strings.Contains(file, "//") || strings.Contains(file, "/.") || strings.ContainsRune(file, '\\') {
		return historyKey("", file)
	}
	return file
}

// sideEntries lists the project's sessions in threaded order. Running
// sessions of the project that the listing lacks (no file yet, or not
// rescanned) are added.
func (m *Model) sideEntries() []sideEntry {
	ws := m.sidebarScope()
	var runLogical, runFile map[string]int
	var runningBySession map[string]int
	if len(ws.running) > 0 {
		runLogical = make(map[string]int, len(ws.running))
		runningBySession = make(map[string]int, len(ws.running))
		for i := range ws.running {
			s := &ws.running[i]
			if s.LogicalID != "" {
				runLogical[s.LogicalID] = i
			} else if s.File != "" {
				if runFile == nil {
					runFile = make(map[string]int, len(ws.running))
				}
				runFile[cleanFilePath(s.File)] = i
			}
			if s.Session != "" {
				if _, exists := runningBySession[s.Session]; !exists {
					runningBySession[s.Session] = i
				}
			}
		}
	}
	seenLogical := make(map[string]bool, len(ws.recent))
	var seenFile map[string]bool
	waiting := ws.recentPages.waitingStart()
	visible := len(ws.recent)
	if waiting >= 0 {
		visible = min(visible, waiting)
	}
	list := make([]sideEntry, 0, visible)
	attach := func(e *sideEntry, s *proto.SessionInfo) {
		e.session, e.status = s.Session, runningStatus(*s)
		e.sum.Modified = max(e.sum.Modified, s.Modified)
	}
	for i := range ws.recent {
		s := &ws.recent[i]
		rIdx, hasRun := -1, false
		if s.LogicalID != "" {
			if seenLogical[s.LogicalID] || ws.hidden[s.LogicalID] {
				continue
			}
			if runLogical != nil {
				rIdx, hasRun = runLogical[s.LogicalID]
				if hasRun && ws.running[rIdx].Hidden {
					continue
				}
			}
			seenLogical[s.LogicalID] = true
		} else {
			if s.File == "" {
				continue
			}
			f := cleanFilePath(s.File)
			if seenFile[f] {
				continue
			}
			if runFile != nil {
				rIdx, hasRun = runFile[f]
				if hasRun && ws.running[rIdx].Hidden {
					continue
				}
			}
			if seenFile == nil {
				seenFile = make(map[string]bool, len(ws.recent))
			}
			seenFile[f] = true
		}
		if waiting >= 0 && i >= waiting {
			continue
		}
		e := sideEntry{sum: *s}
		if hasRun {
			attach(&e, &ws.running[rIdx])
		}
		list = append(list, e)
	}
	for i := range ws.running {
		s := &ws.running[i]
		if s.Hidden || ws.hidden[s.LogicalID] {
			continue
		}
		if s.LogicalID != "" {
			if seenLogical[s.LogicalID] {
				continue
			}
		} else if s.File != "" && seenFile[cleanFilePath(s.File)] {
			continue
		}
		if !sameFile(s.Cwd, ws.cwd) && !sameFile(s.ProjectCwd, ws.cwd) {
			continue
		}
		if s.LogicalID != "" {
			seenLogical[s.LogicalID] = true
		} else if s.File != "" {
			if seenFile == nil {
				seenFile = make(map[string]bool, len(ws.running))
			}
			seenFile[cleanFilePath(s.File)] = true
		}
		e := sideEntry{sum: proto.SessionSummary{NativeDelete: s.NativeDelete, DeleteAll: s.DeleteAll, LogicalID: s.LogicalID, ParentLogicalID: s.ParentLogicalID, File: s.File, NativeID: s.NativeID, Name: s.Name, Cwd: s.Cwd, ProjectCwd: s.ProjectCwd, Modified: s.Modified}}
		if s.Title != "New session" {
			e.sum.FirstMessage = s.Title
		}
		attach(&e, s)
		list = append(list, e)
	}
	// Check after merging live activity. Equal timestamps keep input order.
	for i := range list {
		s := &list[i].sum
		if s.ParentLogicalID != "" || s.ParentFile != "" || (i > 0 && s.Modified > list[i-1].sum.Modified) {
			list = threadedSideEntries(list)
			break
		}
	}
	var tabByFile map[string]*tab
	if len(ws.tabs) > 0 {
		for _, t := range ws.tabs {
			if t.file == "" {
				continue
			}
			k := cleanFilePath(t.file)
			if tabByFile == nil {
				tabByFile = make(map[string]*tab, len(ws.tabs))
			}
			if _, exists := tabByFile[k]; !exists {
				tabByFile[k] = t
			}
		}
	}
	for i := range list {
		e := &list[i]
		e.name = m.summaryTitleRef(&e.sum)
		var matchedTab *tab
		if tabByFile != nil && e.sum.File != "" {
			matchedTab = tabByFile[cleanFilePath(e.sum.File)]
		}
		if matchedTab != nil && matchedTab.meta().Name != "" {
			e.name = matchedTab.meta().Name
		} else if e.session != "" && runningBySession != nil {
			if rIdx, ok := runningBySession[e.session]; ok {
				live := &ws.running[rIdx]
				if name := liveTitle(*live); name != "" && (live.Name != "" || e.sum.Name == "") {
					e.name = name
				}
			}
		}
	}
	return list
}

func threadedSideEntries(list []sideEntry) []sideEntry {
	// The wire identifies parents by logical ID or file, without a fork
	// source-ID check.
	nodes := make([]threads.Node, len(list))
	for i := range list {
		s := &list[i].sum
		var n threads.Node
		if s.LogicalID != "" {
			n.Logical, n.Path = true, s.LogicalID
		} else {
			n.Path = s.File
		}
		if s.ParentLogicalID != "" {
			n.ParentLogical, n.Parent = true, s.ParentLogicalID
		} else {
			n.Parent = s.ParentFile
		}
		n.Modified = s.Modified
		nodes[i] = n
	}
	out := make([]sideEntry, 0, len(list))
	for _, row := range threads.Order(nodes) {
		e := list[row.Index]
		e.depth = row.Depth
		out = append(out, e)
	}
	return out
}

func liveTitle(s proto.SessionInfo) string {
	return sessionTitle(s.Name, s.Title, s.NativeID, s.LogicalID, s.Session)
}

// The sidebar keyboard order is project, New session, Home, Active, Recents.
type sideChoices struct {
	draft   *tab // exact tab reached via New in the selected workspace
	recent  []sideEntry
	actions []render.HistoryAction
	preview bool
	open    []*tab
	remote  map[*tab]*daemonScope
}

func (m *Model) sideChoices() sideChoices {
	ws := m.sidebarScope()
	s := sideChoices{recent: m.sideEntries(), draft: ws.newEditor()}
	// Limit the merged, threaded list, not the raw daemon page.
	long := len(s.recent) > render.HistoryPreview
	s.preview = long && !ws.recentPages.expanded
	if s.preview {
		s.recent = s.recent[:render.HistoryPreview]
	}
	// Even the last page stays behind the loading control until its
	// titles are visible. Don't move Show less under the pointer early.
	if s.preview || ws.recentPages.next != "" || ws.recentPages.waitingStart() > 0 {
		s.actions = append(s.actions, render.HistoryMore)
	}
	if long && !s.preview {
		s.actions = append(s.actions, render.HistoryLess)
	}
	// Pending creations and recovery tabs stay independently accessible.
	for _, t := range m.tabs {
		if t.activeHidden || t == s.draft {
			continue
		}
		if t.idleDraft() && !t.hasDraft() {
			continue
		}
		s.open = append(s.open, t)
	}
	if len(m.parked) > 0 {
		s.remote = make(map[*tab]*daemonScope)
		for _, host := range m.parked {
			for t := range host.cards {
				if t == s.draft {
					continue
				}
				s.open = append(s.open, t)
				s.remote[t] = host
			}
		}
	}
	s.open = append(s.open, m.summaries...)
	slices.SortFunc(s.open, compareActive)
	return s
}

const (
	sideProject = iota
	sideNew
	sideHome
	sideOpen
)

func (s sideChoices) openStart() int   { return sideOpen }
func (s sideChoices) recentStart() int { return sideOpen + len(s.open) }
func (s sideChoices) activeCount() int { return len(s.open) }
func (s sideChoices) actionStart() int { return s.recentStart() + len(s.recent) }
func (s sideChoices) last() int        { return s.actionStart() + len(s.actions) - 1 }

func (s sideChoices) actionAt(choice int) render.HistoryAction {
	if i := choice - s.actionStart(); i >= 0 && i < len(s.actions) {
		return s.actions[i]
	}
	return 0
}

func (m *Model) recentAction(s sideChoices, action render.HistoryAction) tea.Cmd {
	p, rows := m.sidebarRecent()
	if p.busy || p.waitingStart() >= 0 {
		return nil
	}
	switch action {
	case render.HistoryMore:
		p.expanded = true
		if s.preview {
			// The button's index now points to the first revealed item.
			m.choice = s.actionStart()
			return nil
		}
		// Keep focus on the button while loading so repeated Enter cannot
		// activate a session underneath it.
		return m.moreRecent()
	case render.HistoryLess:
		p.expanded = false
		m.side.historyOffset = 0
		// Restore the first page and its continuation without a request.
		if len(p.pages) > 1 {
			p.next = p.pages[1].cursor
			*rows = slices.Delete(*rows, p.pages[1].start, len(*rows))
			p.pages = slices.Delete(p.pages, 1, len(p.pages))
		}
		m.choice = min(s.recentStart(), m.sideChoices().last())
	}
	return nil
}

// All navigation uses the same sorted cards as rendering and hit testing.
func (s sideChoices) activeAt(i int) (*tab, *proto.SessionInfo) {
	t := s.open[i]
	if t.summary != nil && s.remote[t] == nil {
		return nil, t.summary
	}
	return t, nil
}

func (m *Model) selectActive(s sideChoices, i int) tea.Cmd {
	t, r := s.activeAt(i)
	if t != nil {
		return m.activateCard(s, t)
	}
	return m.openRecent(recentTarget{logicalID: r.LogicalID, file: r.File, session: r.Session, cwd: r.Cwd})
}

func (e sideEntry) key() string { return cmp.Or(historyKey(e.sum.LogicalID, e.sum.File), e.session) }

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
	case at < sideOpen:
		m.choice = at
	case at < before.recentStart():
		t := before.open[at-before.openStart()]
		m.choice = sideNew
		if i := slices.Index(after.open, t); i >= 0 {
			m.choice = after.openStart() + i
		}
	case at >= before.actionStart():
		// A page arrived under Load more. Focus its first new row rather
		// than following the button straight to the end of the new page.
		if before.actionAt(at) == render.HistoryMore && len(after.recent) > len(before.recent) {
			m.choice = after.recentStart() + len(before.recent)
			return
		}
		m.choice = sideNew
		if i := slices.Index(after.actions, before.actionAt(at)); i >= 0 {
			m.choice = after.actionStart() + i
		}
	default:
		key := before.recent[at-before.recentStart()].key()
		m.choice = sideNew
		if i := slices.IndexFunc(after.recent, func(e sideEntry) bool { return e.key() == key }); i >= 0 {
			m.choice = after.recentStart() + i
		}
	}
}

func (m *Model) activeChoice() int {
	s := m.sideChoices()
	if m.showDashboard(m.cur) {
		return sideHome
	}
	if i := slices.Index(s.open, m.cur); i >= 0 {
		return s.openStart() + i
	}
	return sideNew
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
		last := s.last()
		if delta > 1 && m.choice < s.actionStart()-1 {
			last = s.actionStart() - 1
		}
		m.choice = min(max(0, m.choice+delta), last)
		return nil
	}
	if action := s.actionAt(m.choice); action != 0 {
		if confirm {
			return m.recentAction(s, action)
		}
		return nil
	}
	if confirm {
		m.sideFocus = false
		m.choice = min(max(0, m.choice), s.last())
	}
	edit := render.Variant(rename, m.askRename, m.askDelete)
	switch i := m.choice; {
	case i == sideProject && confirm:
		return m.openProjectPicker()
	case i == sideNew && confirm:
		return m.newDraft()
	case i == sideHome && confirm:
		return m.goHome()
	case i >= s.recentStart() && i < s.actionStart():
		e := s.recent[i-s.recentStart()]
		if confirm {
			return m.selectEntry(e)
		}
		return m.editRecent(e, edit)
	case i >= s.openStart() && i < s.recentStart():
		index := i - s.openStart()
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

// cardStatus maps a tab to its sidebar status.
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

// Navigation and section headers include the left cell of the highlight.
func (m *Model) inSidebarRow(l render.SidebarLayout, x, y int) bool {
	start, width := m.sideContent()
	padded := l.NewHit(y) || l.HomeHit(y) || y >= 0 && (y == l.OpenHeader || y == l.HistoryHeader)
	return width > 0 && x < start+width && (x >= start || x == start-1 && padded)
}

// sidebarContext builds the render context for a sidebar of height h.
func recentAge(now time.Time, modified int64) string {
	if modified <= 0 {
		return ""
	}
	minutes := max(0, int(now.Sub(time.UnixMilli(modified)).Minutes()))
	switch {
	case minutes >= 1440:
		return strconv.Itoa(minutes/1440) + "d"
	case minutes >= 60:
		return strconv.Itoa(minutes/60) + "h"
	default:
		return strconv.Itoa(minutes) + "m"
	}
}

func (m *Model) sidebarLayoutKey(h, inner int, now time.Time) sideLayoutKey {
	ws := m.sidebarScope()
	draft := ws.newEditor()
	k := sideLayoutKey{
		h:             h,
		inner:         inner,
		theme:         m.opts.Theme,
		ws:            ws,
		cur:           m.cur,
		home:          m.showDashboard(m.cur),
		draft:         draft,
		draftHasText:  draft != nil && draft.hasDraft(),
		sideFocus:     m.sideFocus,
		choice:        m.choice,
		openOffset:    m.side.openOffset,
		historyOffset: m.side.historyOffset,
		pluginOffset:  m.side.pluginOffset,
		connected:     m.workspace != nil || m.conn != nil,
		online:        m.workspaceOnline(),
		daemonName:    m.daemonName(),
		homeDir:       ws.info.Home,
		newKey:        m.opts.Keys.FirstKey("app.session.new", ""),
		homeKey:       m.opts.Keys.FirstKey("mogu.session.home", ""),
		resumeKey:     m.opts.Keys.FirstKey("app.session.resume", ""),
		second:        now.Unix(),
		recentLen:     len(ws.recent),
		runningLen:    len(ws.running),
		tabsLen:       len(m.tabs),
		summariesLen:  len(m.summaries),
		parkedLen:     len(m.parked),
		hiddenLen:     len(ws.hidden),
		projectsLen:   len(ws.projects),
		projectsKnown: ws.projectsKnown,
		selected:      ws.selected,
		cwd:           ws.cwd,
		dirsLen:       len(ws.dirs),
		expanded:      ws.recentPages.expanded,
		recentBusy:    ws.recentPages.busy,
		recentNext:    ws.recentPages.next,
		recentWaiting: ws.recentPages.waitingStart(),
	}
	if k.connected {
		k.pluginsLen = len(ws.info.PluginSidebar)
		if ps := m.pluginState(true); ps != nil {
			k.pluginState = ps
			k.pluginStateFolds = len(ps.Folds)
			k.pluginStateTabs = len(ps.Tabs)
		}
		if f := m.pluginFooter(); f != nil {
			k.footer = f
			k.footerVariant = f.Variant
			k.footerPopover = f.Popover
			k.footerMetersLen = len(f.Meters)
			k.footerDetailsLen = len(f.Details)
		}
	}
	return k
}

func (m *Model) buildSidebarBase(h, inner int, now time.Time) (render.SidebarContext, sideChoices, render.SidebarLayout) {
	s := m.sideChoices()
	ws := m.sidebarScope()
	ctx := render.SidebarContext{
		Home:         ws.info.Home,
		HomeSelected: m.showDashboard(m.cur),
		NewKey:       m.keyLabel("app.session.new"),
		HomeKey:      m.keyLabel("mogu.session.home"),
		ResumeKey:    m.keyLabel("app.session.resume"),
		NewSelected:  s.draft != nil && m.cur == s.draft && !m.showDashboard(m.cur),
		Draft:        s.draft != nil && s.draft.hasDraft(),
		OpenCount:    s.activeCount(), OpenOffset: m.side.openOffset,
		HistoryOffset: m.side.historyOffset, Frame: m.frame,
		Connected: m.workspaceOnline(), DaemonName: m.daemonName(),
	}
	if m.workspace != nil || m.conn != nil {
		ctx.Plugins = m.visibleSidebarCards(ws.info.PluginSidebar)
		ctx.PluginState = m.pluginState(true)
		ctx.PluginTime = now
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
	for _, a := range s.actions {
		ctx.HistoryActions |= a
	}
	ctx.HistoryBusy = ws.recentPages.busy || ws.recentPages.waitingStart() >= 0
	entries := s.recent
	if len(entries) > 0 {
		ctx.History = make([]string, len(entries))
	} else if ws.recentPages.waitingStart() >= 0 {
		ctx.History = []string{m.tr("Loading titles…", "加载标题中…")}
	}
	for i, e := range entries {
		ctx.History[i] = e.name
		label := checkoutLabel(ws.cwd, e.sum.Cwd)
		age := recentAge(now, e.sum.Modified)
		if e.depth != 0 || e.status != "" || age != "" || label != "" {
			if ctx.HistoryMeta == nil {
				ctx.HistoryMeta = make([]render.SidebarHistoryMeta, len(entries))
			}
			ctx.HistoryMeta[i] = render.SidebarHistoryMeta{Depth: e.depth, Age: age, Status: e.status, Checkout: label}
		}
	}
	ctx.LayoutPlugins(inner, h, m.opts.Theme)
	layout := render.SidebarGeometry(h, ctx)
	// Keep the keyboard selection visible and highlighted.
	if m.sideFocus {
		oldHist, oldOpen := ctx.HistoryOffset, ctx.OpenOffset
		switch i := m.choice - s.recentStart(); {
		case m.choice == sideProject:
			ctx.FocusRow = layout.ProjectRow + 1
		case m.choice == sideHome:
			ctx.FocusRow = max(0, layout.HomeRow+1)
		case m.choice == sideNew:
			ctx.FocusRow = max(0, layout.NewRow+1)
		case i >= len(entries):
			ctx.HistoryHover = s.actionAt(m.choice)
			if ctx.HistoryHover != 0 && layout.HistoryVisible > 0 {
				ctx.HistoryOffset = layout.HistoryTotal - layout.HistoryVisible
				m.side.historyOffset = ctx.HistoryOffset
			}
		case i >= 0:
			if layout.HistoryVisible > 0 {
				ctx.HistoryOffset = min(i, max(layout.HistoryOffset, i-layout.HistoryVisible+1))
				m.side.historyOffset = ctx.HistoryOffset
			}
			ctx.HistoryHovered = i + 1
		default:
			open := m.choice - s.openStart()
			if open >= 0 && open < ctx.OpenCount && layout.OpenCount > 0 {
				ctx.OpenOffset = min(open, max(layout.OpenOffset, open-layout.OpenCount+1))
				m.side.openOffset = ctx.OpenOffset
			}
		}
		if ctx.HistoryOffset != oldHist || ctx.OpenOffset != oldOpen {
			layout = render.SidebarGeometry(h, ctx)
		}
	}
	return ctx, s, layout
}

func (m *Model) applySidebarHover(ctx *render.SidebarContext, choices sideChoices, layout render.SidebarLayout, h int) {
	ctx.Frame = m.frame
	if m.sideFocus || !m.side.pointerKnown || !m.pointerInteractive() || m.usageHover.shown {
		return
	}
	x, y := m.side.pointerX, m.side.pointerY
	if m.inSidebarRow(layout, x, y) && y < h {
		ctx.OpenHover = y >= 0 && y == layout.OpenHeader
		ctx.ResumeHover = y >= 0 && y == layout.HistoryHeader
		ctx.HomeHover = layout.HomeHit(y)
		ctx.NewHover = layout.NewHit(y)
		if y >= 0 && y == layout.HistoryActionRow {
			start, width := m.sideContent()
			ctx.HistoryHover = render.HistoryActionAt(*ctx, width, x-start)
		}
		if y == layout.UsageRow {
			start, width := m.sideContent()
			ctx.SettingsHover = render.SidebarFooterCellsFor(width, *ctx).Settings.Contains(x - start)
		}
		if row := y - layout.HistoryStart; len(choices.recent) > 0 && row >= 0 && row < layout.HistoryCount*render.SidebarHistoryRows {
			ctx.HistoryHovered = layout.HistoryOffset + row/render.SidebarHistoryRows + 1
		}
	}
}

func (m *Model) sidebarContext(h int) (render.SidebarContext, sideChoices) {
	ctx, choices, _ := m.sidebarLayout(h)
	return ctx, choices
}

// pointerInteractive is false while a popup or project dialog owns the
// screen.
func (m *Model) pointerInteractive() bool {
	return !m.hasOverlay() && !m.sideFocus && !m.resize.dragging
}

// Prefer the session's current writer over the selection for the next send.
func (m *Model) cardBackend(t *tab) string {
	meta := t.snapshot.Meta
	if meta.ActiveRoute != "" {
		if r, ok := routeByID(m.catalogRows(t), meta.ActiveRoute); ok {
			return r.BackendID
		}
	}
	if meta.Source != "" && meta.Source != "mixed" {
		return meta.Source
	}
	r, _ := m.nextRoute(t)
	return r.BackendID
}

// Keep the wire identity for grouping, even when two labels are the same.
func (m *Model) cardBackendLabel(t *tab, id string) string {
	if id == "" {
		return ""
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

func (s *daemonScope) cardProject(t *tab, cwd string) string {
	root := cmp.Or(s.cardProjectCwd(t), cwd)
	name := baseName(root)
	if j := workspaceProject(s.projects, root); j >= 0 {
		p := s.projects[j]
		name = cmp.Or(p.Name, baseName(p.Cwd))
	}
	if checkout := checkoutLabel(root, cwd); checkout != "" {
		return name + "/" + checkout
	}
	return name
}

func (s *daemonScope) cardProjectCwd(t *tab) string {
	if t.summary != nil && t.summary.ProjectCwd != "" {
		return t.summary.ProjectCwd
	}
	if root := cmp.Or(t.projectCwd, t.snapshot.Meta.ProjectCwd); root != "" {
		return root
	}
	// A tab can temporarily lack a snapshot while opening or reconnecting.
	matches := func(id, session, file string) bool {
		if t.logicalID != "" && id != "" {
			return t.logicalID == id
		}
		return t.session != "" && t.session == session || sameFile(t.file, file)
	}
	for i := range s.running {
		r := &s.running[i]
		if r.ProjectCwd != "" && matches(r.LogicalID, r.Session, r.File) {
			return r.ProjectCwd
		}
	}
	for i := range s.recent {
		r := &s.recent[i]
		if r.ProjectCwd != "" && matches(r.LogicalID, "", r.File) {
			return r.ProjectCwd
		}
	}
	return ""
}

func (m *Model) sessionRows(s sideChoices, layout render.SidebarLayout) []render.SessionRow {
	hovered := m.cardHoverIndex(layout)
	focused := -1
	if m.sideFocus {
		focused = m.choice - s.openStart()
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
		scope := &m.daemonScope
		var started time.Time
		skew := m.skew
		var title, backend, label, status, host, cwd string
		t, r := s.activeAt(i)
		if r != nil {
			title = cmp.Or(line(liveTitle(*r)), m.tr("Untitled session", "未命名会话"))
			backend, status, cwd, host = r.Source, runningStatus(*r), r.Cwd, names[m.daemonKey()]
			label = m.cardBackendLabel(s.open[i], backend)
			if r.WorkingStartedAt > 0 {
				started = time.UnixMilli(r.WorkingStartedAt)
			}
		} else if s.remote[t] != nil {
			scope = s.remote[t]
			card := scope.cards[t]
			title, backend, status = card.title, card.backend, card.status
			label = cmp.Or(card.backendLabel, line(backend))
			cwd, started, skew = t.cwd, card.started, scope.skew
			host = names[scope.key]
			if w := m.watches[scope.key]; w != nil && (w.refused || w.incompatible || w.retry > 0) {
				status = "error" // the marker shows it; the detail line keeps its layout
			}
		} else {
			title, backend, status = m.tabName(t), m.cardBackend(t), m.cardStatus(t)
			label = m.cardBackendLabel(t, backend)
			cwd, started, host = t.cwd, t.runStarted(), names[m.daemonKey()]
		}
		project := scope.cardProject(s.open[i], cwd)
		if backend != "" {
			backends[backend] = true
		}
		rows[i] = render.SessionRow{
			Name: title, Host: host, Project: project, Backend: label, Status: status,
			Selected: t != nil && t == m.cur && !m.showDashboard(t), Hovered: i == hovered || i == focused,
		}
		if (status == "working" || status == "input") && !started.IsZero() {
			rows[i].Elapsed = max(0, now.Add(skew).Sub(started)).Truncate(time.Second).String()
		}
	}
	if len(backends) < 2 {
		for i := range rows {
			rows[i].Backend = ""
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

func (m *Model) sidebarLayout(h int) (render.SidebarContext, sideChoices, render.SidebarLayout) {
	_, inner := m.sideContent()
	now := time.Now().Add(m.sidebarScope().skew)
	key := m.sidebarLayoutKey(h, inner, now)
	c := &m.side.cache
	if !c.valid || c.key != key {
		ctx, choices, layout := m.buildSidebarBase(h, inner, now)
		key.openOffset = m.side.openOffset
		key.historyOffset = m.side.historyOffset
		key.pluginOffset = m.side.pluginOffset
		c.valid, c.key, c.ctx, c.choices, c.layout = true, key, ctx, choices, layout
	}
	ctx := c.ctx
	m.applySidebarHover(&ctx, c.choices, c.layout, h)
	return ctx, c.choices, c.layout
}

// sidebarView renders the sidebar (w×h cells) as rows.
func (m *Model) sidebarView(w, h int) []string {
	ctx, choices, layout := m.sidebarLayout(h)
	m.side.openOffset, m.side.historyOffset = layout.OpenOffset, layout.HistoryOffset
	m.side.pluginOffset = layout.PluginOffset
	if m.side.cache.valid {
		m.side.cache.key.openOffset = m.side.openOffset
		m.side.cache.key.historyOffset = m.side.historyOffset
		m.side.cache.key.pluginOffset = m.side.pluginOffset
	}
	m.lay.sideTimer = ctx.PluginTimerVisible(layout.PluginOffset, layout.PluginCount)
	start, _ := m.sideContent()
	if ctx.PluginState != nil && m.side.pointerKnown && m.pluginPointerActive() {
		ctx.PluginHoverX, ctx.PluginHoverY = m.side.pointerX-start, m.side.pointerY
	}
	rows, buttons := render.SidebarRowsWithLayout(m.sessionRows(choices, layout), m.opts.Theme, w, h, ctx, layout)
	for _, btn := range buttons {
		btn.X += start
		m.lay.pluginButtons = append(m.lay.pluginButtons, btn)
	}
	return rows
}

// sidebarClick handles a left click inside the sidebar.
func (m *Model) sidebarClick(x, y int) tea.Cmd {
	ctx, choices, layout := m.sidebarLayout(m.height)
	entries := choices.recent
	if y >= 0 && y == layout.OpenHeader {
		return nil
	}
	hovered := m.cardHoverIndex(layout) // hover before the press
	if !(m.lay.fullSide && y >= 0 && y == layout.HistoryActionRow) {
		m.sideFocus = false
	}
	if !m.inSidebarRow(layout, x, y) {
		return nil
	}
	switch m.footerTargetIn(ctx, layout, x, y) {
	case footerSettings:
		return m.openSettings("")
	case footerDaemon:
		m.openDaemonMenu()
		return nil
	}
	start, width := m.sideContent()
	switch {
	case y == layout.ProjectRow || (y == layout.ProjectRow+1 && ctx.ProjectCwd != ""):
		return m.openProjectPicker()
	case y >= 0 && y == layout.HistoryActionRow:
		return m.recentAction(choices, render.HistoryActionAt(ctx, width, x-start))
	case y >= 0 && y == layout.HistoryHeader:
		return m.openResume(false)
	case layout.HomeHit(y):
		return m.goHome()
	case layout.NewHit(y):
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
				rememberClosed(&m.closedLive, liveKey(*r), runningStatus(*r))
				card := choices.open[i]
				m.forgetActive(m.daemonKey(), card)
				m.summaries = slices.DeleteFunc(m.summaries, func(t *tab) bool { return t == card })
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
	ctx, choices, layout := m.sidebarLayout(m.height)
	switch {
	case layout.PluginCount > 0 && y >= layout.PluginRow && y < layout.PluginStart+layout.PluginCount:
		m.side.pluginOffset = min(max(0, layout.PluginOffset+delta), layout.PluginTotal-layout.PluginCount)
	case y >= layout.OpenStart && y < layout.OpenStart+layout.OpenCount*render.SidebarSessionRows:
		m.side.openOffset = min(max(0, layout.OpenOffset+delta), max(0, ctx.OpenCount-layout.OpenCount))
	case y >= layout.HistoryStart && y < layout.HistoryStart+layout.HistoryVisible:
		offset := min(max(0, layout.HistoryOffset+delta), layout.HistoryTotal-layout.HistoryVisible)
		if offset == layout.HistoryOffset {
			return nil
		}
		m.side.historyOffset = offset
		// On the full-screen sidebar, don't let keyboard focus undo the wheel.
		if m.sideFocus && m.choice >= choices.recentStart() {
			first := choices.recentStart() + offset
			last := min(first+layout.HistoryVisible-1, choices.actionStart()-1)
			m.choice = min(max(first, m.choice), max(first, last))
		}
	}
	return nil
}
