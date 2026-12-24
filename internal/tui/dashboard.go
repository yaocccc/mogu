package tui

import (
	"fmt"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// Only Home displays the dashboard. Neither a blank draft nor a conversation
// without messages subscribes to its data.
//
// History statistics are the daemon's: every client subscribed with
// dashboard.subscribe shares one scan and receives whole view.Dashboard
// replacements (dashboard.changed). While the dashboard is visible, plugin
// cards alone need only a passive subscription, which does not request scans.
// At most one subscribe/unsubscribe is in flight, so a quick toggle
// can never reach the daemon out of order. Text and meter cards are part of
// the same Dashboard snapshots. The worktree card reads
// fs.git{withLines} for the tab's directory. Layout and welcome text are this
// client's own preferences (tui.json "dashboard", "dashboardWelcome").

const (
	actDashGit         = "dashboard-git"
	dashboardWelcomeID = "welcome"
	dashboardRestoreID = "restore-defaults"
	// The worktree card and message header share one throttled fs.git read.
	worktreeEvery = 5 * time.Second
)

type dashState struct {
	// data is the last accepted snapshot. It survives reconnects to the same
	// daemon (revisions keep increasing) and is dropped for another daemon.
	data *view.Dashboard

	// Subscription on connection generation gen.
	gen             uint64
	active, passive bool // last requested subscription and its mode
	inflight        bool // a subscribe/unsubscribe awaits its response
	off, passiveOff bool // do not retry a refused mode on this connection
	version         uint64

	// Meter countdowns can change even when passive snapshots stay unchanged.
	meterTickPending bool

	// Worktree card and message header.
	gitCwd     string
	gitHint    worktreeHint
	gitWake    bool
	git        *view.GitStatus
	gitReady   bool
	gitPending bool
	gitChecked time.Time
	gitVersion uint64

	// Last laid-out document and its inputs.
	doc        render.DashboardDoc
	docTab     int
	model      render.Dashboard
	key        dashKey
	keyLayout  []config.DashboardWidget
	keyWidgets []proto.PluginWidget
	keyMeters  []dashMeterMeta
	built      bool
}

type dashMeterMeta struct {
	id, variant, popover string
	meters, details      int
}

type dashKey struct {
	w, h          int
	tabID         int
	tabCwd        string
	themeName     string
	theme         config.Theme
	welcomeSet    bool
	welcome       string
	connected     bool
	active        bool
	off           bool
	data          *view.Dashboard
	dataRev       uint64
	dataLoading   bool
	dataFailed    bool
	dataWindow    *view.ActivityWindow
	dataCardsLen  int
	dataMetersLen int
	gitCwdMatch   bool
	git           *view.GitStatus
	gitReady      bool
	gitVersion    uint64
	pluginState   *render.DisplayState
	pluginFolds   int
	pluginTabs    int
	keyModel      string
	keyThink      string
	keyResume     string
	dayYear       int
	dayOfYear     int
	meterMinute   int64
	pluginSecond  int64
}

func (m *Model) showDashboard(t *tab) bool {
	if t == nil || !t.home || !t.draftOnly() || t.hasItems() || t.sending || len(t.uncertain) != 0 || t.hasQueuedNext() {
		return false
	}
	meta := t.meta()
	return !meta.Busy && len(meta.Dialogs) == 0
}

// dashboardVisible reports whether the focused tab's dashboard is on screen.
func (m *Model) dashboardVisible() bool {
	if m.height < 8 || m.width < 1 {
		return false
	}
	if _, full := m.sideWidth(m.width, m.height); full {
		return false
	}
	return m.showDashboard(m.cur)
}

// needsHistory reports whether any history-fed widget is enabled.
func (m *Model) needsHistory() bool {
	return slices.ContainsFunc(render.HistoryWidgets[:], m.opts.Dashboard.Enabled)
}

// ensureDashboard reconciles the subscription and the worktree card with
// what is on screen. It runs after every update, so the desired state always
// converges; it sends nothing while a dashboard request is in flight.
func (m *Model) ensureDashboard() tea.Cmd {
	d := &m.dash
	if d.gen != m.generation {
		// The old connection's subscription and replies are gone.
		d.gen, d.active, d.passive, d.inflight = m.generation, false, false, false
		d.off, d.passiveOff, d.gitPending, d.meterTickPending = false, false, false, false
		d.gitVersion++
		d.gitChecked = time.Time{}
		d.git, d.gitReady, m.git.status = nil, false, nil
	}
	if m.conn == nil {
		return nil
	}
	visible := m.dashboardVisible()
	var cmds []tea.Cmd
	history := visible && !d.off && m.needsHistory()
	passive := visible && !history && !d.passiveOff
	want := history || passive
	if !d.inflight && (want != d.active || passive != d.passive) {
		d.active, d.passive, d.inflight = want, passive, true
		d.version++
		method := render.Variant(want, proto.MethodDashboardSubscribe, proto.MethodDashboardUnsubscribe)
		var params any
		if passive {
			params = proto.DashboardSubscribeParams{Passive: true}
		}
		cmds = append(cmds, m.call(request{method: method, version: d.version}, params))
	}
	if t := m.cur; t != nil && m.height >= 8 && !m.lay.fullSide {
		if g := m.branch(t); visible && m.opts.Dashboard.Enabled("worktree") || needsGitLines(g) {
			var hint worktreeHint
			if t.ready && g != nil {
				hint = worktreeHint{g.Branch, g.Staged, g.Modified, t.snapshot.Meta.Busy}
			}
			cmds = append(cmds, m.requestWorktree(t.cwd, hint, time.Now()))
		} else {
			d.gitHint = worktreeHint{}
		}
	}
	return tea.Batch(cmds...)
}

type dashboardMeterTick struct{ gen uint64 }

// A passive Dashboard has no periodic history events. Wake it at the next
// daemon minute without occupying the faster animation timer.
func (m *Model) dashboardMeterTick() tea.Cmd {
	d := &m.dash
	if d.meterTickPending {
		return nil
	}
	tick := func(now time.Time) tea.Cmd {
		d.meterTickPending = true
		gen := m.generation
		return tea.Tick(now.Truncate(time.Minute).Add(time.Minute).Sub(now), func(time.Time) tea.Msg { return dashboardMeterTick{gen} })
	}
	counting := func(now time.Time, meters []view.PluginMeter, details []view.PluginFooterDetail) bool {
		minute := now.Truncate(time.Minute).UnixMilli()
		return slices.ContainsFunc(meters, func(v view.PluginMeter) bool { return v.ResetAt > minute }) ||
			slices.ContainsFunc(details, func(v view.PluginFooterDetail) bool { return v.ResetAt > minute })
	}
	h := &m.usageHover
	if f := h.target.footer; h.shown && f != nil {
		now := time.Now().Add(m.sidebarScope().skew)
		if counting(now, f.Meters, f.Details) {
			return tick(now)
		}
	}
	if m.lay.sideW > 0 {
		ws := m.sidebarScope()
		now := time.Now().Add(ws.skew)
		if cardsCounting(m.visibleSidebarCards(ws.info.PluginSidebar), now) {
			return tick(now)
		}
	}
	if d.data != nil && m.dashboardVisible() {
		now := time.Now().Add(m.skew)
		if cardsCounting(m.dashboardCards(d.data.PluginCards), now) {
			return tick(now)
		}
		for _, card := range m.visiblePluginMeters(d.data.PluginMeters) {
			var details []view.PluginFooterDetail
			if r := h.target.meter; h.shown && r != nil && r.Card.ID == card.ID {
				details = card.Details
			}
			if counting(now, card.Meters, details) {
				return tick(now)
			}
		}
	}
	return nil
}

func cardsCounting(cards []view.PluginCard, now time.Time) bool {
	minute := now.Truncate(time.Minute).UnixMilli()
	var counting func([]view.DisplayBlock) bool
	counting = func(blocks []view.DisplayBlock) bool {
		for _, b := range blocks {
			if b.Kind == "meter" && b.ResetAt > minute || counting(b.Blocks) {
				return true
			}
			for _, r := range b.Rows {
				if counting(r.Blocks) {
					return true
				}
			}
			for _, tab := range b.Tabs {
				if counting(tab.Blocks) {
					return true
				}
			}
		}
		return false
	}
	return slices.ContainsFunc(cards, func(c view.PluginCard) bool { return counting(c.Blocks) })
}

type worktreeHint struct {
	branch           string
	staged, modified int
	busy             bool
}

// A wake only prompts Update to reconcile the currently visible tab.
// It carries no request or data from the previous checkout.
type worktreeWake struct{}

func (m *Model) requestWorktree(cwd string, hint worktreeHint, now time.Time) tea.Cmd {
	d := &m.dash
	if cwd != d.gitCwd || hint.branch != "" && hint.branch != d.gitHint.branch && (d.git == nil || d.git.Branch != hint.branch) {
		d.gitCwd, d.git, d.gitReady, d.gitPending, d.gitChecked = cwd, nil, false, false, time.Time{}
	}
	changed := d.gitHint != hint
	d.gitHint = hint
	if delay := worktreeEvery - now.Sub(d.gitChecked); delay > 0 {
		// A short turn can finish inside the cache window. Check once
		// after expiry even if there are no more keystrokes or UI ticks.
		if changed && hint.branch != "" && !hint.busy && !d.gitWake {
			d.gitWake = true
			return tea.Tick(delay, func(time.Time) tea.Msg { return worktreeWake{} })
		}
		return nil
	}
	if d.gitPending {
		return nil
	}
	d.gitPending, d.gitChecked, d.gitWake = true, now, false
	d.gitVersion++
	return m.call(request{method: proto.MethodFSGit, action: actDashGit, cwd: cwd, version: d.gitVersion}, proto.FSGitParams{Cwd: cwd, WithLines: true})
}

func (m *Model) worktreeReady(r request, g *view.GitStatus) {
	d := &m.dash
	if r.version != d.gitVersion || r.cwd != d.gitCwd {
		return
	}
	d.git, d.gitReady, d.gitPending = g, true, false
	if r.cwd == m.previewCwd() {
		// Keep the project branch when the shared query replaces a plain
		// one. Only the active worktree cache owns the line totals.
		m.git.version++
		m.git.cwd, m.git.status = r.cwd, nil
		if g != nil {
			status := *g
			status.LinesKnown, status.AddedLines, status.DeletedLines = false, 0, 0
			m.git.status = &status
		}
	}
}

// dashboardSettled handles a subscribe/unsubscribe response or error.
func (m *Model) dashboardSettled(r request, e *proto.Error) {
	d := &m.dash
	if r.version != d.version {
		return
	}
	d.inflight = false
	if e != nil && r.method == proto.MethodDashboardSubscribe {
		// No history source can still mean a working plugin-only dashboard.
		if d.passive {
			d.passiveOff = true
		} else {
			d.off = true
		}
		d.active, d.passive = false, false
	}
}

// dashboardData accepts a whole snapshot: a subscribe reply or an event
// while subscribed. Late events after an unsubscribe and older revisions of
// the same daemon are dropped.
func (m *Model) dashboardData(v view.Dashboard) {
	d := &m.dash
	if !d.active {
		return
	}
	if d.data != nil && v.Revision < d.data.Revision {
		return
	}
	d.data = &v
}

// dashboardForget drops data of a previous daemon (revisions restart).
func (m *Model) dashboardForget() {
	m.dash.data = nil
	m.dash.gitCwd, m.dash.git, m.dash.gitReady = "", nil, false
}

// dashboardModel maps the client's state to render data.
func (m *Model) dashboardModel(t *tab) render.Dashboard {
	key := func(action, preferred, fallback string) string {
		s := m.compactKey(action, preferred)
		if s == "—" {
			return fallback
		}
		return s
	}
	tr := m.tr
	d := render.Dashboard{Welcome: m.opts.DashboardWelcome, Layout: m.opts.Dashboard, Shortcuts: []render.DashboardShortcut{
		{Key: key("app.model.select", "ctrl+l", "/model"), Label: tr("Select model", "选择模型")},
		{Key: key("app.thinking.cycle", "shift+tab", tr("Unbound", "未绑定")), Label: tr("Thinking level", "思考档位")},
		{Key: key("app.session.resume", "ctrl+r", "/resume"), Label: tr("Resume session", "恢复会话")},
		{Key: "/help", Label: tr("All shortcuts", "全部快捷键")},
	}}
	if g := &m.dash; g.gitCwd == t.cwd {
		d.Git, d.GitReady = g.git, g.gitReady
	}
	// The daemon already drops statistics that are not for its current day
	// (Window.Stats == nil); Stale alone only marks a cached snapshot and its
	// statistics are still today's.
	data := m.dash.data
	connected := m.conn != nil
	failed := m.dash.off || (data != nil && data.Failed)
	waiting := connected && m.dash.active && !failed && (data == nil || data.Loading)
	d.Disconnected = !connected
	var window *render.ActivityWindow
	if data != nil {
		d.PluginCards = m.dashboardCards(data.PluginCards)
		d.PluginState = m.pluginState(false)
		d.PluginMeters = m.visiblePluginMeters(data.PluginMeters)
		if len(d.PluginMeters) > 0 || d.PluginState != nil && len(d.PluginCards) > 0 {
			d.PluginTime = time.Now().Add(m.skew).Truncate(time.Second)
			d.MeterTime = d.PluginTime.Truncate(time.Minute)
		}
		if w, ok := render.WireActivityWindow(data.Window); ok {
			window = &w
			if w.Stats != nil {
				d.Date = w.Today() // the daemon's calendar day
			}
		}
	}
	switch {
	case window != nil:
		d.Activity = window
		d.StatsLoading = window.Stats == nil && waiting
	case waiting:
		// Waiting for the daemon's first snapshot: a skeleton heatmap.
		skeleton := render.NewActivityWindow(time.Now().Add(m.skew))
		d.Activity, d.ActivityLoading, d.StatsLoading = &skeleton, true, true
	}
	if d.Date.IsZero() {
		now := time.Now().Add(m.skew)
		d.Date = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	}
	return d
}

func dashMeterSnapshot(data *view.Dashboard) []dashMeterMeta {
	if data == nil || len(data.PluginMeters) == 0 {
		return nil
	}
	out := make([]dashMeterMeta, len(data.PluginMeters))
	for i := range data.PluginMeters {
		c := &data.PluginMeters[i]
		out[i] = dashMeterMeta{
			id: c.ID, variant: c.Variant, popover: c.Popover,
			meters: len(c.Meters), details: len(c.Details),
		}
	}
	return out
}

func (d *dashState) sameMeters(data *view.Dashboard) bool {
	if data == nil {
		return len(d.keyMeters) == 0
	}
	if len(d.keyMeters) != len(data.PluginMeters) {
		return false
	}
	for i := range data.PluginMeters {
		c := &data.PluginMeters[i]
		m := d.keyMeters[i]
		if m.id != c.ID || m.variant != c.Variant || m.popover != c.Popover ||
			m.meters != len(c.Meters) || m.details != len(c.Details) {
			return false
		}
	}
	return true
}

func (m *Model) dashboardCacheKey(t *tab, w, h int, now time.Time, hasLiveRows bool) dashKey {
	d := &m.dash
	data := d.data
	k := dashKey{
		w:           w,
		h:           h,
		tabID:       t.id,
		tabCwd:      t.cwd,
		themeName:   m.opts.ThemeName,
		theme:       m.opts.Theme,
		connected:   m.conn != nil,
		active:      d.active,
		off:         d.off,
		data:        data,
		gitCwdMatch: d.gitCwd == t.cwd,
		gitVersion:  d.gitVersion,
		keyModel:    m.opts.Keys.FirstKey("app.model.select", "ctrl+l"),
		keyThink:    m.opts.Keys.FirstKey("app.thinking.cycle", "shift+tab"),
		keyResume:   m.opts.Keys.FirstKey("app.session.resume", "ctrl+r"),
	}
	if m.opts.DashboardWelcome != nil {
		k.welcomeSet, k.welcome = true, *m.opts.DashboardWelcome
	}
	if k.gitCwdMatch {
		k.git, k.gitReady = d.git, d.gitReady
	}
	if data != nil {
		k.dataRev = data.Revision
		k.dataLoading = data.Loading
		k.dataFailed = data.Failed
		k.dataWindow = data.Window
		k.dataCardsLen = len(data.PluginCards)
		k.dataMetersLen = len(data.PluginMeters)
		if ps := m.pluginState(false); ps != nil {
			k.pluginState = ps
			k.pluginFolds = len(ps.Folds)
			k.pluginTabs = len(ps.Tabs)
		}
		if k.dataMetersLen > 0 || (k.pluginState != nil && k.dataCardsLen > 0) {
			k.meterMinute = now.Unix() / 60
			if hasLiveRows {
				k.pluginSecond = now.Unix()
			}
		}
	}
	if data == nil || data.Window == nil || data.Window.Stats == nil {
		k.dayYear, k.dayOfYear = now.Year(), now.YearDay()
	}
	return k
}

// dashboardDoc lays out the dashboard for the main pane, reusing the last
// document while nothing it shows has changed.
func (m *Model) dashboardDoc(t *tab, w, h int) render.DashboardDoc {
	d := &m.dash
	now := time.Now().Add(m.skew)
	k := m.dashboardCacheKey(t, w, h, now, len(d.doc.LiveRows) > 0)
	if d.built && d.key == k && slices.Equal(d.keyLayout, m.opts.Dashboard) && slices.Equal(d.keyWidgets, m.info.PluginWidgets) && d.sameMeters(d.data) {
		return d.doc
	}
	model := m.dashboardModel(t)
	doc := model.Document(w, h, m.opts.Theme)
	if len(doc.LiveRows) > 0 && d.data != nil && (len(d.data.PluginMeters) > 0 || (k.pluginState != nil && len(d.data.PluginCards) > 0)) {
		k.pluginSecond = now.Unix()
	} else {
		k.pluginSecond = 0
	}
	d.doc, d.docTab, d.model, d.key = doc, t.id, model, k
	d.keyLayout = slices.Clone(m.opts.Dashboard)
	d.keyWidgets = slices.Clone(m.info.PluginWidgets)
	d.keyMeters = dashMeterSnapshot(d.data)
	d.built = true
	return d.doc
}

func (m *Model) dashboardActivityLoading() bool {
	if m.conn == nil || !m.dash.active || m.dash.off {
		return false
	}
	data := m.dash.data
	if data != nil {
		if data.Failed || !data.Loading {
			return false
		}
		if _, ok := render.WireActivityWindow(data.Window); ok {
			return false
		}
	}
	return true
}

// dashboardPulsing reports whether the visible heatmap is a pulsing skeleton.
func (m *Model) dashboardPulsing() bool {
	return m.dashboardVisible() && m.opts.Dashboard.Enabled("activity") && m.dashboardActivityLoading()
}

// dashboardRows renders the visible part of the dashboard (h rows).
func (m *Model) dashboardRows(t *tab, w, h int) []string {
	doc := m.dashboardDoc(t, w, h)
	t.dashOffset = max(0, min(t.dashOffset, doc.LineCount()-h))
	end := min(doc.LineCount(), t.dashOffset+h)
	m.lay.pluginTimer = render.TimerVisible(doc.LiveRows, t.dashOffset, h)
	rows := slices.Clone(doc.Rows[min(t.dashOffset, end):end])
	for _, btn := range doc.Buttons {
		if btn.Y >= t.dashOffset && btn.Y < end {
			x, y := btn.X, btn.Y-t.dashOffset
			btn.X += m.lay.mainX
			btn.Y += m.lay.bodyTop - t.dashOffset
			hover := btn.DeleteActionID != "" && m.side.pointerKnown && m.pluginPointerActive() && btn.Contains(m.side.pointerX, m.side.pointerY)
			if hover {
				line := backdrop(rows[y], x, x+btn.Width)
				overlay(rows, []string{btn.HoverRow(line, m.side.pointerX, m.opts.Theme)}, x, y, w)
			}
			m.lay.pluginButtons = btn.AppendTargets(m.lay.pluginButtons, hover)
		}
	}
	doc.Pulse(rows, t.dashOffset, m.frame)
	for len(rows) < h {
		rows = append(rows, "")
	}
	if !m.usageHover.shown {
		m.overlayActivityTooltip(t, doc, rows, w)
	}
	return rows
}

// activityHoverAt resolves the heatmap day under main-pane cell (x, y).
func (m *Model) activityHoverAt(t *tab, x, y int) (render.ActivityCell, bool) {
	l := m.lay
	if !m.showDashboard(t) || !m.dash.built || m.dash.docTab != t.id || !m.pointerInteractive() || m.top() != nil ||
		y < l.bodyTop || y >= l.bodyTop+l.bodyHeight-t.askHeight || x < 0 || x >= l.mainW {
		return render.ActivityCell{}, false
	}
	return m.dash.doc.ActivityAt(t.dashOffset+y-l.bodyTop, x)
}

// overlayActivityTooltip draws a non-interactive day tooltip next to
// the pointer, leaving the document rows (and their geometry) unchanged.
func (m *Model) overlayActivityTooltip(t *tab, doc render.DashboardDoc, rows []string, w int) {
	s := m.side
	if !s.pointerKnown || m.lay.fullSide || m.inSide(s.pointerX) || !m.pointerInteractive() || m.top() != nil {
		return
	}
	x, y := s.pointerX-m.lay.mainX, s.pointerY-m.lay.bodyTop
	height := len(rows)
	if y < 0 || y >= height || x < 0 || x >= w {
		return
	}
	cell, ok := doc.ActivityAt(t.dashOffset+y, x)
	if !ok {
		return
	}
	th := m.opts.Theme
	label := fmt.Sprintf("%d turns", cell.Count)
	if cell.Count == 1 {
		label = "1 turn"
	}
	date := cell.Date.Format(time.DateOnly)
	labels := []string{date, label}
	if height < 4 {
		labels = []string{date + " · " + label}
	}
	bw := 0
	for _, l := range labels {
		bw = max(bw, ansi.StringWidth(l))
	}
	bw = min(w, bw+4)
	bx := x + 1
	if bx+bw > w {
		bx = max(0, x-bw)
	}
	var body []string
	if bw >= 5 && height >= len(labels)+2 {
		styled := make([]string, len(labels))
		for i, l := range labels {
			styled[i] = paint(fit(l, bw-4), th.Text)
		}
		body = plainBox(styled, bw, " ", th.Border)
	} else {
		for _, l := range labels {
			body = append(body, paint(fit(l, bw), th.Text))
		}
	}
	by := max(0, min(height-len(body), y-len(body)/2))
	if bx <= x && x < bx+bw {
		if y >= len(body) {
			by = y - len(body)
		} else if y+1+len(body) <= height {
			by = y + 1
		}
	}
	m.lay.activityTip = popupGeom{x: bx, y: by + m.lay.bodyTop, w: bw, h: len(body), active: true}
	overlay(rows, body, bx, by, w)
}

// ---- settings (/setting → Dashboard) ----

// dashboardWidgetNamesZH are the Chinese widget names, matching the widget
// titles in render/dashboard.go; the English ones come from
// config.DashboardWidgetName.
var dashboardWidgetNamesZH = map[string]string{
	"activity": "活动", "today": "今日", "worktree": "工作区", "model-usage": "模型使用",
	"token-usage": "Token 用量", "project-activity": "项目活动", "weekly-activity": "每周活动",
	"keyboard-shortcuts": "快捷键",
}

// dashboardWidgetName names a widget in the UI language.
func (m *Model) dashboardWidgetName(id string) string {
	if name, ok := dashboardWidgetNamesZH[id]; ok && m.opts.Theme.Language == i18n.Chinese {
		return name
	}
	return config.DashboardWidgetName(id)
}

func (m *Model) projectTitle(t *tab) string {
	if t.projectCwd != "" {
		return line(m.displayPath(t.cwd))
	}
	if i := m.projectIndex(); i >= 0 && m.projects[i].Cwd == t.cwd && m.projects[i].Name != "" {
		return line(m.projects[i].Name)
	}
	if i := workspaceProject(m.projects, t.cwd); i >= 0 && m.projects[i].Name != "" {
		return line(m.projects[i].Name)
	}
	if t.cwd != "" {
		return line(baseName(t.cwd))
	}
	return m.tr("New session", "新会话")
}

func (m *Model) homeView(t *tab, w, h int) ([]string, *tea.Cursor) {
	rows := make([]string, h)
	if h == 0 {
		return rows, nil
	}
	top, bottom := 0, h-1
	if h >= 3 {
		rows[0] = m.headerRow(t, w)
		top++
		if h >= 24 {
			top++
		}
	}
	if h >= 8 && w >= 8 {
		rows[bottom] = "  " + m.inputFooter(t, w-4, bottom)
		bottom--
	}
	if status := m.workingLine(t); status != "" && bottom > top+1 {
		rows[bottom] = " " + status
		bottom--
	}
	m.lay.bodyTop, m.lay.bodyHeight = top, bottom-top
	m.lay.editorTop = h
	if top < bottom {
		copy(rows[top:bottom], m.dashboardRows(t, w, bottom-top))
	}
	hint := m.tr("Type to start", "输入即新建") + " · " + m.keyLabel("app.session.resume") + m.tr(" Resume · / Commands", " 恢复 · / 命令")
	if w < 38 {
		hint = m.tr("Type", "输入") + " · " + m.keyLabel("app.session.resume") + " · /"
	}
	rows[bottom] = paint(clip("  "+hint, w), m.opts.Theme.Muted)
	rows = fitRows(rows, w, h)
	m.overlaySummary(rows, w)
	m.overlayFooter(t, rows, w)
	if p := m.top(); p != nil {
		return m.placePopup(rows, p, w, h, h)
	}
	return rows, nil
}
