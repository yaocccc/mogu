// Package tui renders daemon snapshots. Tabs hold presentation state only
// (draft, scroll, folds); every business operation goes through the daemon
// protocol. The package never reads session files or the agent directory,
// or starts agent processes. The floating shell is strictly client-local.
//
// The look follows pi-goui: its sidebar (render.Sidebar), transcript, status
// row and framed editor with footer are ported, not imitated.
//
// File map: model.go (state, update loop, ticks) · conn.go (transport,
// reconnect, ordered sequences) · receive.go (events and responses) · tab.go
// (the client's own tabs: drafts, echo, history) · sessions.go
// (open/focus/close tabs, rename/delete) · drafts.go (local drafts, staged
// model/thinking via models.preview, create on first send) · projects.go
// (named projects: sidebar dropdown, ⋯ menu, add/rename form) · keys.go
// (central keymap, key dispatch, send) · commands.go (slash commands) ·
// completion.go (slash and @file completion) · popup.go (modal layer) ·
// dialogs.go (extension dialogs) · questionnaire.go (ask-question) ·
// footer.go (model panel: models, thinking, Fastmode) · dashboard.go (the
// empty-session dashboard and Dashboard settings) · fast.go (Codex
// Fastmode) · pickers.go (model/thinking cycling, resume, theme, help) ·
// settings.go (/setting) · language.go (per-Model UI language) ·
// sidebar.go, sidebar_tooltip.go, sidebar_footer.go (sidebar glue) · git.go (branch
// via fs.git) ·
// view.go (layout, status row, editor footer) · inspector.go (tool details
// pane) · mouse.go · toast.go · format.go.
package tui

import (
	"cmp"
	"context"
	"errors"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
)

type Options struct {
	Cwd, File string
	Continue  bool
	// Theme.Language is the UI language (config.LoadLanguage); an unset or
	// invalid value means English.
	Theme     config.Theme
	ThemeName string
	Keys      config.Bindings
	// SidebarRight puts the sidebar on the right; Mogu's default (zero
	// value) is the left, see tui.json "sidebarPosition".
	SidebarRight bool
	// Notice is shown as a warning once the TUI starts (e.g. a bad tui.json).
	Notice string
	// Dashboard and DashboardWelcome are the empty-session page's widget
	// layout and welcome text (tui.json); nil means the defaults.
	Dashboard        config.DashboardLayout
	DashboardWelcome *string
	// HiddenPluginSidebar holds this client's hidden sidebar card IDs.
	HiddenPluginSidebar []string
	// LocalCwd is the client's own working directory when it talks to a
	// daemon by address without --cwd. It is only a hint: a registered
	// project containing it is selected; it is never used as a directory
	// on the daemon host otherwise.
	LocalCwd string
	// LinkClick is what clicking a file or link in a message does:
	// config.LinkClickOpen (also the empty value) or config.LinkClickCopy.
	LinkClick string
	// TerminalMode selects the floating window or the entire message pane.
	TerminalMode string
	// TerminalWidth and TerminalHeight size the floating terminal as
	// percentages of the screen; zero means config.DefaultTerminalPercent.
	TerminalWidth, TerminalHeight int
	// DaemonLocal is true when the daemon came from local discovery (no
	// --url and no MOGU_URL); its alias key is config.LocalDaemonAliasKey.
	DaemonLocal bool
	// Connect builds the dialer of a daemon chosen in the daemon menu
	// (daemon_switch.go); nil disables switching.
	Connect func(DaemonTarget) Dialer
	// LocalAddress reports the public address of the locally discovered
	// daemon for deduplication only. Connect still uses its private socket.
	LocalAddress func() string
	// RefusedDaemon is the last workspace when its saved pairing was
	// rejected during startup, before falling back to local discovery.
	RefusedDaemon string
	// WorkDir is the client's working directory: the project directory on
	// a local daemon switched to, and a hint on a remote one (LocalCwd).
	WorkDir string
}

// Dialer connects (or reconnects) to the daemon.
type Dialer func(context.Context) (*client.Client, proto.DaemonInfo, error)

type Model struct {
	ctx      context.Context
	dial     Dialer
	conn     *client.Client
	info     proto.DaemonInfo
	opts     Options
	terminal clientTerminal
	// pluginNames also reserves removed names until the connection changes.
	pluginNames            map[string]pluginAlias
	pluginSeq              uint64             // latest one-shot view request, never replayed
	pluginActions          map[pluginRow]bool // in-flight controls share the row lock
	pluginHome, pluginSide pluginSurface
	// language is this client's UI language (language.go); opts.Theme
	// carries a copy to the renderers.
	language i18n.Language

	// Summaries are sidebar cards only, never part of transcript reattachment.
	running    []proto.SessionInfo
	openedLive bool
	summaries  []*tab
	activeSeq  int
	// daemonURL is the credential-free address dialed last (kept while
	// reconnecting); daemonAliases are the names from tui.json, read at
	// startup, when the daemon menu opens and after a rename.
	daemonURL     string
	daemonAliases map[string]string
	recent        []proto.SessionSummary
	recentPages   recentPager
	tabs          []*tab // ordered; never empty
	cur           *tab
	nextID        int

	// pairing is the add-daemon form's running attempt (daemon_pair.go);
	// pairDaemon and pairWait replace client.PairDaemon and the event
	// reader in tests.
	pairing    *daemonPairForm
	pairDaemon pairFunc
	pairWait   func(<-chan pairEvent) tea.Cmd

	// Daemon switching (daemon_switch.go): one foreground workspace; the
	// other daemons' tabs and project state wait in parked, by alias key.
	// startDial is the daemon the client started with (it may carry a
	// --token credential which is never saved, drawn or logged).
	// The chat connection follows the selected Active tab. While viewing a
	// different host, workspace retains the sidebar's selected daemon.
	workspace      *daemonScope
	afterConnect   func() tea.Cmd // single workspace UI action awaiting connection
	parked         map[string]*daemonScope
	watches        map[string]*daemonWatch // live lists of visited or explicitly followed daemons
	visited        bool
	closedLive     map[string]string // closed cards in this workspace, while still running
	startDial      Dialer
	startKey       string
	startURL       string
	link           daemonLink
	routeThinking  map[string]string
	routeSpeed     map[string]string // tui.json "routeSpeed": explicit nonshared speed
	modelGroup     *string           // tui.json "modelGroup": nil unset, "" All, else a backend ID
	modelGroupRead bool
	needCwd        bool // the current daemon's project directory waits for daemon.info

	// Projects (projects.*): the list is the daemon user's, shared with
	// pi-goui; the selection is ours. opts.Cwd is the selected project's
	// directory. Without projects support the directory alone is used.
	projects      []proto.Project
	selected      proto.ProjectRef // zero: none selected
	projectsKnown bool             // the daemon answered projects.list
	launchCwd     string           // --cwd, the local working directory or the daemon's default
	localCwd      string           // Options.LocalCwd: only a hint to find a project
	picker        *cardSelection
	form          *projectForm
	askedSetup    bool
	// previews caches models.preview{cwd} for drafts, by directory.
	previews map[string]*proto.ModelsPreviewResult
	// Desired speeds and pending writes belong to instances on this connection.
	speeds        map[string]proto.SpeedState
	speedSetting  map[string]bool
	footerVersion uint64

	width, height int
	lay           layout
	queuePreview  *nativeQueuePreview
	imageLayer    *imageLayer
	preview       *imagePreview
	kittyQueryID  int
	kitty         *kittyPreview
	// pointerShape is the last OSC 22 shape sent; empty before any.
	pointerShape string
	quitting     bool

	sideHidden bool // user collapsed the sidebar on wide screens
	sideFocus  bool // keyboard focus is in the sidebar
	choice     int
	side       sideState
	dirs       []string // recent project directories (sessions.dirs)
	git        gitState
	skew       time.Duration // daemon clock minus local clock
	usageHover usageHoverState
	// dash is the dashboard feed, worktree card and layout (dashboard.go).
	dash dashState
	// themePreview is the open theme page while it previews palettes.
	themePreview *themePage
	// inspector is the open tool details pane.
	inspector toolInspector
	toolFocus toolCardFocus
	childGen  uint64 // last child session page (child_page.go)
	// sel is the one mouse selection (selection.go).
	sel mouseSelection
	// target opens clicked files and links (message_target.go).
	target targetLauncher
	// resize is the dragged divider and the panes' widths (panel_resize.go).
	resize panelResize

	modals      []*popup
	summary     *summaryState
	summaryByID map[string]*summaryPrefs // logical sessions on the current daemon
	answered    map[string]bool          // dialog keys answered locally, awaiting the patch
	toast       toast

	retry    time.Duration
	retryAt  time.Time
	attempts int

	hidden                                   map[string]bool // successful hides on this connection, including pre-hidden-field daemons
	generation, historyVersion, popupVersion uint64
	startup                                  bool
	// startupHistory: the startup history arrived before the first project
	// list and waits for it (continueStartup).
	startupHistory bool
	frame          int
	ticking        bool
	lastClear      time.Time
	// manualPump: tests feed connection events themselves.
	manualPump bool
	// readClipboard reads the system clipboard (ReadClipboard; tests stub
	// it); termPaste waits for an OSC 52 fallback answer (attach.go).
	readClipboard func(context.Context) (ClipboardContent, error)
	termPaste     *terminalPaste
}

func New(ctx context.Context, c *client.Client, info proto.DaemonInfo, dial Dialer, opts Options) *Model {
	opts.ThemeName = cmp.Or(opts.ThemeName, config.DefaultThemeName)
	opts.TerminalMode = cmp.Or(opts.TerminalMode, config.TerminalFloating)
	opts.TerminalWidth = cmp.Or(opts.TerminalWidth, config.DefaultTerminalPercent)
	opts.TerminalHeight = cmp.Or(opts.TerminalHeight, config.DefaultTerminalPercent)
	m := &Model{
		ctx: ctx, conn: c, dial: dial, opts: opts, launchCwd: opts.Cwd, localCwd: opts.LocalCwd,
		answered: map[string]bool{}, previews: map[string]*proto.ModelsPreviewResult{},
		startup: true, retry: 250 * time.Millisecond,
	}
	m.opts.Dashboard = m.opts.Dashboard.Normalized()
	m.language = render.Variant(opts.Theme.Language.Valid(), opts.Theme.Language, i18n.English)
	m.opts.Theme.Language = m.language
	m.setInfo(info)
	m.rememberDaemon(c)
	m.daemonAliases, _ = config.DaemonAliases()
	m.parked = map[string]*daemonScope{}
	m.watches = make(map[string]*daemonWatch)
	m.visited = c != nil
	m.startDial, m.startKey, m.startURL = dial, m.daemonKey(), m.daemonURL
	m.cur = m.addTab(opts.Cwd) // the startup draft
	if opts.Notice != "" {
		m.warn(opts.Notice)
	}
	return m
}

// setInfo records the daemon identity and its clock offset.
func (m *Model) setInfo(info proto.DaemonInfo) {
	if contextBinding(m.info) != contextBinding(info) {
		m.dismissBoundView()
	}
	m.info = info
	m.summary = nil // Rebuild even pinned drafts from the new connection's registry.
	m.pluginNames = nil
	m.setPluginCommands(info.PluginCommands)
	m.skew = daemonSkew(info)
}

func daemonSkew(info proto.DaemonInfo) time.Duration {
	if info.Now > 0 {
		return time.Until(time.UnixMilli(info.Now))
	}
	return 0
}

func (m *Model) current() *tab { return m.cur }

func (m *Model) sideLeft() bool { return !m.opts.SidebarRight }

// sid is the focused tab's daemon handle, "" for a draft.
func (m *Model) sid() string { return m.cur.session }

func (m *Model) Init() tea.Cmd {
	cmd := tea.Batch(m.bootstrap(), m.followOnStartup())
	if m.kittyQueryID != 0 {
		return tea.Batch(cmd, tea.Raw(kittyQuery(m.kittyQueryID)))
	}
	return cmd
}

type tickMsg struct{ pluginOnly bool }

// frameEvery is pi-goui's animation tick (sweeps assume 80ms frames).
const frameEvery = 80 * time.Millisecond

// needsTick reports whether anything on screen changes with time. An idle
// client does not wake up.
func (m *Model) needsTick(now time.Time) (bool, time.Duration) {
	_, every := m.nextTick(now)
	return every > 0, every
}

func (m *Model) nextTick(now time.Time) (tickMsg, time.Duration) {
	if ok, every := m.frameTick(now); ok {
		return tickMsg{}, every
	}
	delay := m.pluginTimerDelay(now)
	// Update schedules before View can discover a moved or hidden toast.
	// Recheck once after layout, without polling an idle hovered toast.
	if delay == 0 && !m.lay.timersKnown && m.toast.remaining > 0 {
		delay = 500 * time.Millisecond
	}
	return tickMsg{pluginOnly: true}, delay
}

func (m *Model) frameTick(now time.Time) (bool, time.Duration) {
	if m.conn == nil {
		return true, 250 * time.Millisecond
	}
	for _, s := range m.running {
		if s.Status == proto.StatusWorking || s.Phase == proto.PhaseStarting {
			return true, frameEvery
		}
	}
	var waitingTimer bool
	for key, s := range m.parked {
		if w := m.watches[key]; w == nil || !w.online {
			continue
		}
		for _, card := range s.cards {
			if card.status == "working" {
				return true, frameEvery
			}
			if m.lay.sideW > 0 && card.status == "input" && !card.started.IsZero() {
				waitingTimer = true
			}
		}
	}
	// A frame after the transcript scrollbar expires hides it.
	t := m.cur
	if t.sending || t.creating || t.snapshot.Meta.Busy || t.snapshot.Meta.Compacting || t.scrollbarVisible(now) {
		return true, frameEvery
	}
	if m.inspector.child.animatingTools() && m.inspectorOpen() {
		return true, frameEvery
	}
	if m.dashboardPulsing() {
		return true, frameEvery
	}
	if waitingTimer || m.toast.remaining == 0 && m.toastActive(now) {
		return true, 500 * time.Millisecond
	}
	for _, t := range m.tabs {
		if m.lay.sideW > 0 && t.ready && t.snapshot.Meta.Status == proto.StatusWaiting && t.snapshot.Meta.Working.Active {
			return true, 500 * time.Millisecond
		}
		if t.ask != nil && !t.ask.deadline.IsZero() {
			return true, 500 * time.Millisecond
		}
	}
	for _, p := range m.modals {
		if !p.deadline.IsZero() {
			return true, 500 * time.Millisecond
		}
	}
	// Neither layout nor an automatic viewport read can progress while the
	// pane covers a dirty transcript. Closing it triggers View immediately.
	pending := t.needsLayout()
	covered := pending && m.terminalPaneVisible()
	if !covered && t.ready && pending && len(t.snapshot.Items) > 0 && !m.lay.fullSide && m.height >= 8 && !m.showDashboard(t) {
		return true, frameEvery
	}
	if d := t.deferred; d != nil && !d.due.IsZero() && (!covered || d.manual) {
		return true, max(time.Millisecond, d.due.Sub(now))
	}
	if t.doc.LiveSecond != 0 || m.inspector.liveTimer() {
		return true, time.Second - time.Duration(now.Nanosecond())
	}
	return false, 0
}

func (m *Model) ensureTick() tea.Cmd {
	if m.ticking {
		return nil
	}
	msg, every := m.nextTick(time.Now())
	if every == 0 {
		return m.dashboardMeterTick()
	}
	m.ticking = true
	return tea.Tick(every, func(time.Time) tea.Msg { return msg })
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if tick, ok := msg.(tickMsg); ok && tick.pluginOnly {
		// Render-only clocks (plugin timers and toast rechecks) must
		// not poll the worktree or re-read the active view.
		m.ticking = false
		return m, m.ensureTick()
	}
	cmd := m.update(msg)
	// The dashboard subscription follows what is on screen after every
	// message (dashboard.go); tests drive m.update and reconcile explicitly.
	return m, tea.Batch(cmd, m.ensureDashboard(), m.ensureTick(), m.ensureChildPoll(), m.updatePointer())
}

// update handles one message, then loads what an open model panel lacks.
func (m *Model) update(msg tea.Msg) tea.Cmd {
	m.lay.timersKnown = false
	if m.imageVisible() && m.imageInput(msg) {
		return nil
	}
	if m.terminalVisible() {
		if cmd, handled := m.terminalInput(msg); handled {
			return cmd
		}
	}
	cmd := m.handle(msg)
	if m.conn == nil || !m.opts.DaemonLocal {
		m.terminal.open = false
	} else if m.terminal.shell != nil {
		m.syncTerminalSize()
	}
	m.reapPairing()
	m.settleThemePreview()
	m.syncLanguage()
	m.syncInspector()
	m.syncSelection()
	m.usageValid()
	if m.resizing() && !m.resizeValid() {
		m.finishResize()
	}
	return tea.Batch(cmd, m.ensureFooter(), m.ensureSummary(), m.pollDeferred(time.Now()), m.imageGraphics(msg))
}

func (m *Model) handle(msg tea.Msg) tea.Cmd {
	if v, ok := msg.(tea.MouseMsg); ok && m.toast.remaining > 0 && !m.toastAt(v.Mouse().X, v.Mouse().Y) {
		m.resumeToast()
	}
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.closeUsage()
		m.finishResize() // the widths are clamped afresh; a held divider is let go
		m.width, m.height = v.Width, v.Height
		m.invalidateViews()
	case terminalUpdate:
		return m.terminalUpdated(v)
	case summaryRefresh:
		if s := m.currentSummary(); s != nil && s.timer && s.owner.pluginSeq == uint64(v) {
			return m.readSummary(s)
		}
	case namedRefresh:
		return m.refreshNamed(v)
	case childPollMsg:
		return m.childPoll(v)
	case dashboardMeterTick:
		if v.gen == m.generation {
			m.dash.meterTickPending = false
		}
	case tickMsg:
		m.ticking = false
		m.frame++
		return m.expireDialogs()
	case watchMsg:
		return m.receiveWatch(v)
	case watchRecentMsg:
		return m.watchRecentReady(v)
	case pluginActionReply:
		return m.finishPluginAction(v)
	case retryMsg:
		return tea.Batch(m.retried(v), m.syncNamedTool())
	case wireMsg:
		if v.gen != m.generation {
			return nil
		}
		if v.closed {
			return m.disconnected()
		}
		// Only the active subscription can replace a named view's parent.
		// History and deferred reads can also do so at the same revision.
		t := m.cur
		var revision uint64
		if t != nil {
			revision = t.snapshot.Revision
		}
		cmd := m.receive(v.Message)
		if p := m.namedPane(); p != nil && t != nil && t.id == p.tabID {
			r, _ := v.Tag.(request)
			if t.snapshot.Revision != revision || !t.ready ||
				r.tab == t.id && (r.method == proto.MethodSessionSubscribe || r.method == proto.MethodSessionHistory || r.method == proto.MethodSessionItemChunk) {
				cmd = tea.Batch(cmd, m.syncNamedTool())
			}
		}
		return tea.Batch(cmd, m.next())
	case delayedHistory:
		if v.gen == m.generation && v.version == m.historyVersion {
			return tea.Batch(m.history(), m.requestDirs(), m.refreshChangedResume())
		}
	case resumeSearch:
		if p := m.findPopup("resume"); p != nil && p.version == v.version {
			return m.resumePage(p, "")
		}
	case fileQuery:
		return m.queryFiles(v)
	case localFailure:
		if v.gen == m.generation {
			if m.requestTab(v.req).staleAction(v.req) {
				return nil
			}
			if v.req.method == proto.MethodSessionWorkerTranscript {
				if m.settleChild(v.req) == nil {
					return nil
				}
				if errors.Is(v.err, context.DeadlineExceeded) {
					return m.warn(m.tr("Recording read timed out · retrying", "会话记录读取超时 · 将重试"))
				}
			}
			m.fail(v.req.method + m.tr(": result unknown, not resent automatically · ", ": 结果未知，未自动重发 · ") + v.err.Error())
			return m.disconnected()
		}
	case tea.KeyPressMsg:
		return m.key(v)
	case tea.MouseClickMsg:
		return m.click(v.Mouse())
	case tea.MouseWheelMsg:
		return m.wheel(v.Mouse())
	case tea.MouseMotionMsg:
		if m.moveResize(v.Mouse()) {
			m.side.pointerKnown, m.side.pointerX, m.side.pointerY = true, v.X, v.Y
			return nil
		}
		m.drag(v.Mouse())
		m.trackPointer(v.X, v.Y)
		m.trackToast()
		return m.trackUsageHover(v.X, v.Y)
	case tea.MouseReleaseMsg:
		if m.resizing() {
			// A divider gesture never copies (panel_resize.go).
			m.moveResize(tea.Mouse{X: v.X, Y: v.Y, Button: tea.MouseLeft})
			m.finishResize()
			return nil
		}
		return m.release(v.Mouse())
	case targetResolved:
		return m.targetResolved(v)
	case draftEdited:
		return m.finishDraftEdit(v)
	case targetDone:
		m.targetDone(v)
	case usageHoverMsg:
		m.receiveUsageHover(v)
	case tea.PasteMsg:
		return m.paste(v.Content)
	case clipboardRead:
		return m.clipboardDone(v)
	case tea.ClipboardMsg:
		return m.terminalClipboard(v)
	case pairEvent:
		return m.pairDone(v)
	}
	return nil
}
