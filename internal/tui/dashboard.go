package tui

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// The dashboard follows pi-goui internal/core/ui/dashboard.go and
// settings_dashboard.go: it is the empty-session page (a draft, or an open
// session without any message and without a pending echo) and disappears as
// soon as the conversation has content.
//
// History statistics are the daemon's: every client subscribed with
// dashboard.subscribe shares one scan and receives whole view.Dashboard
// replacements (dashboard.changed). A client subscribes only while its
// dashboard is on screen and shows a history widget, and unsubscribes when it
// leaves. At most one subscribe/unsubscribe is in flight, so a quick toggle
// can never reach the daemon out of order. The worktree card reads
// fs.git{withLines} for the tab's directory. Layout and welcome text are this
// client's own preferences (tui.json "dashboard", "dashboardWelcome").

const (
	actDashGit         = "dashboard-git"
	dashboardWelcomeID = "welcome"
	dashboardRestoreID = "restore-defaults"
	// worktreeEvery throttles the worktree card's fs.git refresh (pi-goui
	// requestGit uses the same five seconds).
	worktreeEvery = 5 * time.Second
)

type dashState struct {
	// data is the last accepted snapshot. It survives reconnects to the same
	// daemon (revisions keep increasing) and is dropped for another daemon.
	data *view.Dashboard

	// Subscription on connection generation gen.
	gen      uint64
	active   bool // daemon-side state last requested
	inflight bool // a subscribe/unsubscribe awaits its response
	off      bool // subscribing failed on gen (older daemon): no retry
	version  uint64

	// Worktree card.
	gitCwd     string
	git        *view.GitStatus
	gitReady   bool
	gitPending bool
	gitChecked time.Time
	gitVersion uint64

	// Last laid-out document and its inputs.
	doc    render.DashboardDoc
	docTab int
	model  render.Dashboard
	key    dashKey
	built  bool
}

type dashKey struct {
	w, h  int
	theme string
}

// showDashboard is pi-goui's showStartupInfo: a tab without any transcript
// item and without a pending echo, either a draft or a synced session.
func (m *Model) showDashboard(t *tab) bool {
	if t == nil || t.echo != nil || t.sending || t.creating || len(t.snapshot.Items) > 0 {
		return false
	}
	if t.draftOnly() {
		return true
	}
	return t.session != "" && t.ready && t.meta().Phase != proto.PhaseFailed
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
	for _, id := range render.HistoryWidgets {
		if m.opts.Dashboard.Enabled(id) {
			return true
		}
	}
	return false
}

// ensureDashboard reconciles the subscription and the worktree card with
// what is on screen. It runs after every update, so the desired state always
// converges; it sends nothing while a dashboard request is in flight.
func (m *Model) ensureDashboard() tea.Cmd {
	d := &m.dash
	if d.gen != m.generation {
		// The old connection's subscription and replies are gone.
		d.gen, d.active, d.inflight, d.off, d.gitPending = m.generation, false, false, false, false
	}
	if m.conn == nil {
		return nil
	}
	visible := m.dashboardVisible()
	var cmds []tea.Cmd
	if want := visible && m.needsHistory(); want != d.active && !d.inflight && !d.off {
		d.active, d.inflight = want, true
		d.version++
		method := proto.MethodDashboardUnsubscribe
		if want {
			method = proto.MethodDashboardSubscribe
		}
		cmds = append(cmds, m.call(request{method: method, version: d.version}, nil))
	}
	if visible && m.opts.Dashboard.Enabled("worktree") {
		cmds = append(cmds, m.requestWorktree(m.cur.cwd, time.Now()))
	}
	return tea.Batch(cmds...)
}

// requestWorktree refreshes the worktree card of cwd at most every five
// seconds; a new directory starts over and drops the old one's replies.
func (m *Model) requestWorktree(cwd string, now time.Time) tea.Cmd {
	d := &m.dash
	if cwd != d.gitCwd {
		d.gitCwd, d.git, d.gitReady, d.gitPending, d.gitChecked = cwd, nil, false, false, time.Time{}
		d.gitVersion++
	}
	if d.gitPending || (!d.gitChecked.IsZero() && now.Sub(d.gitChecked) < worktreeEvery) {
		return nil
	}
	d.gitPending, d.gitChecked = true, now
	d.gitVersion++
	return m.call(request{method: proto.MethodFSGit, action: actDashGit, cwd: cwd, version: d.gitVersion}, proto.FSGitParams{Cwd: cwd, WithLines: true})
}

func (m *Model) worktreeReady(r request, g *view.GitStatus) {
	d := &m.dash
	if r.version != d.gitVersion || r.cwd != d.gitCwd {
		return
	}
	d.git, d.gitReady, d.gitPending = g, true, false
}

// dashboardSettled handles a subscribe/unsubscribe response or error.
func (m *Model) dashboardSettled(r request, e *proto.Error) {
	d := &m.dash
	if r.version != d.version {
		return
	}
	d.inflight = false
	if e != nil {
		d.active = false
		// An older daemon (unknown_method) or a refusal: the history widgets
		// say so, and this connection does not ask again.
		d.off = r.method == proto.MethodDashboardSubscribe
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

// dashboardModel maps the client's state to render data. Times are only
// read at day (heading) and minute (quota countdown) resolution so an
// unchanged dashboard keeps its laid-out document.
func (m *Model) dashboardModel(t *tab) render.Dashboard {
	key := func(action, preferred, fallback string) string {
		s := m.compactKey(action, preferred)
		switch {
		case s == "—":
			return fallback
		case strings.HasPrefix(s, "^"):
			return strings.ToUpper(s)
		case s == "shift+tab":
			return "Shift+Tab"
		}
		return s
	}
	tr := m.tr
	d := render.Dashboard{Welcome: m.opts.DashboardWelcome, Layout: m.opts.Dashboard, Shortcuts: []render.DashboardShortcut{
		{Key: key("app.model.select", "ctrl+l", "/model"), Label: tr("Select model", "选择模型")},
		{Key: key("app.thinking.cycle", "shift+tab", tr("Unbound", "未绑定")), Label: tr("Thinking level", "思考档位")},
		{Key: key("app.session.resume", "ctrl+y", "/resume"), Label: tr("Resume session", "恢复会话")},
		{Key: "/hotkeys", Label: tr("All shortcuts", "全部快捷键")},
	}}
	if quotas := m.displayQuota(); len(quotas) > 0 {
		for i := range quotas {
			quotas[i].Now = quotas[i].Now.Truncate(time.Minute)
		}
		d.Quotas = quotas
	}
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

// dashboardDoc lays out the dashboard for the main pane, reusing the last
// document while nothing it shows has changed.
func (m *Model) dashboardDoc(t *tab, w, h int) render.DashboardDoc {
	model := m.dashboardModel(t)
	k := dashKey{w: w, h: h, theme: m.opts.ThemeName}
	d := &m.dash
	if !d.built || d.docTab != t.id || d.key != k || !reflect.DeepEqual(d.model, model) {
		d.doc, d.docTab, d.key, d.model, d.built = model.Document(w, h, m.opts.Theme), t.id, k, model, true
	}
	return d.doc
}

// dashboardPulsing reports whether the visible heatmap is a pulsing skeleton.
func (m *Model) dashboardPulsing() bool {
	return m.dashboardVisible() && m.opts.Dashboard.Enabled("activity") && m.dashboardModel(m.cur).ActivityLoading
}

// dashboardRows renders the visible part of the dashboard (h rows).
func (m *Model) dashboardRows(t *tab, w, h int) []string {
	doc := m.dashboardDoc(t, w, h)
	t.dashOffset = max(0, min(t.dashOffset, doc.LineCount()-h))
	end := min(doc.LineCount(), t.dashOffset+h)
	rows := slices.Clone(doc.Rows[min(t.dashOffset, end):end])
	doc.Pulse(rows, t.dashOffset, m.frame)
	for len(rows) < h {
		rows = append(rows, "")
	}
	m.overlayActivityTooltip(t, doc, rows, w)
	return rows
}

// activityHoverAt resolves the heatmap day under main-pane cell (x, y).
func (m *Model) activityHoverAt(t *tab, x, y int) (render.ActivityCell, bool) {
	l := m.lay
	if !m.showDashboard(t) || !m.dash.built || m.dash.docTab != t.id || !m.pointerInteractive() || m.top() != nil ||
		y < l.bodyTop || y >= l.bodyTop+l.bodyHeight || x < 0 || x >= l.mainW {
		return render.ActivityCell{}, false
	}
	return m.dash.doc.ActivityAt(t.dashOffset+y-l.bodyTop, x)
}

// overlayActivityTooltip draws pi-goui's non-interactive day tooltip next to
// the pointer, leaving the document rows (and their geometry) unchanged.
func (m *Model) overlayActivityTooltip(t *tab, doc render.DashboardDoc, rows []string, w int) {
	s := m.side
	if !s.pointerKnown || m.lay.fullSide || m.inSide(s.pointerX) || !m.pointerInteractive() || m.top() != nil {
		return
	}
	x, y := s.pointerX-m.lay.mainX, s.pointerY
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
		border := func(s string) string { return paint(s, th.Border) }
		body = append(body, border("╭"+strings.Repeat("─", bw-2)+"╮"))
		for _, l := range labels {
			body = append(body, border("│")+" "+paint(fit(l, bw-4), th.Text)+" "+border("│"))
		}
		body = append(body, border("╰"+strings.Repeat("─", bw-2)+"╯"))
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
	overlay(rows, body, bx, by, w)
}

// ---- settings (/dashboard) ----

// openDashboardSettings lists the widgets in display order with their
// on/off state, then the welcome message and "restore defaults", like
// pi-goui's Dashboard settings. Enter/Space toggles, [ and ] move.
func (m *Model) openDashboardSettings(selected string) tea.Cmd {
	p := m.findPopup("dashboard")
	if p == nil {
		p = newPopup(kindList, m.tr("Dashboard settings", "Dashboard 设置"))
		p.tag = "dashboard"
		p.extra = dashboardSettingsKeys
		p.move = func(m *Model, p *popup) { m.dashboardSettingsHelp(p) }
		// A click pops the list first; keep it open like the keys do.
		p.choose = func(m *Model, o option) tea.Cmd {
			m.push(p)
			return m.editDashboard(p, o.value, 0)
		}
		m.push(p)
	}
	m.refreshDashboardSettings(p, selected)
	return nil
}

func dashboardSettingsKeys(m *Model, p *popup, ch string) (tea.Cmd, bool) {
	o, ok := p.chosen()
	if !ok {
		return nil, false
	}
	match := func(a string) bool { return m.opts.Keys.Match(a, ch) }
	switch {
	case ch == "space" || match("tui.select.confirm") || match("tui.input.submit"):
		return m.editDashboard(p, o.value, 0), true
	case ch == "[":
		return m.editDashboard(p, o.value, -1), true
	case ch == "]":
		return m.editDashboard(p, o.value, 1), true
	}
	return nil, false
}

func (m *Model) refreshDashboardSettings(p *popup, selected string) {
	if selected == "" {
		if o, ok := p.chosen(); ok {
			selected = o.value
		}
	}
	p.title = m.tr("Dashboard settings", "Dashboard 设置")
	layout := m.opts.Dashboard.Normalized()
	p.options = make([]option, 0, len(layout)+2)
	for _, w := range layout {
		state := m.tr("[on]  ", "[显示] ")
		if w.Hidden {
			state = m.tr("[off] ", "[隐藏] ")
		}
		p.options = append(p.options, option{value: w.ID, label: state + m.dashboardWidgetName(w.ID)})
	}
	p.options = append(p.options,
		option{value: dashboardWelcomeID, label: m.tr("Welcome message…", "欢迎语…"), detail: m.tr("edit text", "编辑文字")},
		option{value: dashboardRestoreID, label: m.tr("Restore default layout", "恢复默认布局"), detail: m.tr("widget order and visibility", "组件顺序与开关")})
	p.selected = 0
	p.selectValue(selected)
	m.dashboardSettingsHelp(p)
}

// dashboardWidgetNamesZH are the Chinese widget names, matching the widget
// titles in render/dashboard.go; the English ones come from
// config.DashboardWidgetName.
var dashboardWidgetNamesZH = map[string]string{
	"activity": "活动", "today": "今日", "worktree": "工作区", "model-usage": "模型使用",
	"token-usage": "Token 用量", "project-activity": "项目活动", "weekly-activity": "每周活动",
	"plan-usage": "套餐用量", "keyboard-shortcuts": "快捷键",
}

// dashboardWidgetName names a widget in the UI language.
func (m *Model) dashboardWidgetName(id string) string {
	if name, ok := dashboardWidgetNamesZH[id]; ok && m.opts.Theme.Language == i18n.Chinese {
		return name
	}
	return config.DashboardWidgetName(id)
}

func (m *Model) dashboardSettingsHelp(p *popup) {
	cancel := m.keyLabel("tui.select.cancel")
	p.help = m.tr("Enter/Space toggle · [ ] move · ", "Enter/Space 开关 · [ ] 移动 · ") + cancel + m.tr(" close", " 关闭")
	if o, ok := p.chosen(); ok && o.value == dashboardWelcomeID {
		p.help = m.tr("Enter edit · ", "Enter 编辑 · ") + cancel + m.tr(" close", " 关闭")
	} else if ok && o.value == dashboardRestoreID {
		p.help = m.tr("Enter restore defaults · ", "Enter 恢复默认 · ") + cancel + m.tr(" close", " 关闭")
	}
}

// editDashboard toggles (move 0) or moves a widget, edits the welcome text
// or restores the default layout, then saves the layout in tui.json.
func (m *Model) editDashboard(p *popup, id string, move int) tea.Cmd {
	if id == dashboardWelcomeID {
		if move != 0 {
			return nil
		}
		m.editDashboardWelcome()
		return nil
	}
	layout := m.opts.Dashboard.Normalized()
	if id == dashboardRestoreID {
		if move != 0 {
			return nil
		}
		defaults := config.DashboardLayout(nil).Normalized()
		if slices.Equal(layout, defaults) {
			return nil
		}
		layout = defaults
	} else {
		i := slices.IndexFunc(layout, func(w config.DashboardWidget) bool { return w.ID == id })
		if i < 0 || i+move < 0 || i+move >= len(layout) {
			return nil
		}
		if move == 0 {
			layout[i].Hidden = !layout[i].Hidden
		} else {
			layout[i], layout[i+move] = layout[i+move], layout[i]
		}
	}
	m.opts.Dashboard = layout
	if err := config.SaveDashboardLayout(layout); err != nil {
		m.fail(m.tr("Dashboard layout applied, but saving failed: ", "Dashboard 布局已应用，但保存失败：") + err.Error())
	}
	if p != nil {
		m.refreshDashboardSettings(p, id)
	}
	return nil
}

// editDashboardWelcome edits the welcome message; blank hides it.
func (m *Model) editDashboardWelcome() {
	p := newPopup(kindEditor, m.tr("Dashboard welcome message", "Dashboard 欢迎语"))
	p.tag, p.hasEdit = "dashboard-welcome", true
	p.edit.Area.Placeholder = m.tr("Leave empty to hide the welcome message", "留空则隐藏欢迎语")
	p.edit.SetValue(render.DashboardWelcomeText(m.opts.DashboardWelcome, m.opts.Theme.Language))
	p.help = m.tr("Enter newline · ^s save · ", "Enter 换行 · ^s 保存 · ") + m.keyLabel("tui.select.cancel") + m.tr(" cancel", " 取消")
	p.submit = func(m *Model, text string) tea.Cmd {
		value := render.DashboardWelcomeText(&text, m.opts.Theme.Language)
		m.opts.DashboardWelcome = &value
		if err := config.SaveDashboardWelcome(value); err != nil {
			m.fail(m.tr("Welcome message applied, but saving failed: ", "欢迎语已应用，但保存失败：") + err.Error())
		} else {
			m.notice(m.tr("Welcome message saved", "欢迎语已保存"))
		}
		return nil
	}
	m.push(p)
}
