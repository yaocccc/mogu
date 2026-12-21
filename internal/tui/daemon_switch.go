package tui

import (
	"errors"
	"fmt"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
)

// Switching daemons from the daemon menu (popup_daemon.go). One TUI holds
// one foreground connection: choosing another daemon closes that connection
// (its daemon keeps running its sessions; a disconnect is not an
// unsubscribe) and dials the chosen one at once. Everything that belongs to
// a daemon (tabs with their drafts, focus and scroll, the project selection,
// the info used to detect a restart) is parked by alias key and restored on
// the way back, where the tabs are reattached like after a reconnect. What
// only describes the connection (dashboard, git, model previews, open
// panels) starts over. Messages of the old
// connection are dropped by its generation, so nothing of one daemon
// (handles, files, directories, dialog answers) reaches another.

// DaemonTarget is a daemon the TUI can switch to.
type DaemonTarget struct {
	// Local is this machine's daemon: local discovery and its private socket.
	Local bool
	// URL and Token are a remote daemon's address and paired device
	// credential. The token is never drawn, logged or put in a message.
	URL, Token string
}

// daemonLink is the state of reaching the current daemon.
type daemonLink struct {
	switching  bool // a switch awaits its first connection
	chatOnly   bool // selecting an Active card never changes the saved workspace
	warned     bool // the switch's connection failure was reported once
	authFailed bool // the daemon refused the credential: retries stopped
}

// daemonScope is what a daemon parks while another one is current.
type daemonScope struct {
	key, url                  string
	local                     bool
	info                      proto.DaemonInfo
	tabs                      []*tab
	cur                       *tab
	cwd, launchCwd, localCwd  string
	needCwd                   bool
	recent                    []proto.SessionSummary
	recentPages               recentPager
	running                   []proto.SessionInfo
	hidden                    map[string]bool
	dirs                      []string
	skew                      time.Duration
	projects                  []proto.Project
	selected                  proto.ProjectRef
	projectsKnown, askedSetup bool
	startup, startupHistory   bool
	historyOffset             int
	visited, openedLive       bool
	watchOnly                 bool // restored in the background, never selected in this run
	closedLive                map[string]string
	summaryByID               map[string]*summaryPrefs
	cards                     map[*tab]parkedCard
}

// daemonItem is a daemon the menu offers besides the current one.
type daemonItem struct {
	key   string // alias key ("local" for this machine's daemon)
	url   string // remote address; "" for this machine's daemon
	local bool
	saved bool // a saved address: it can be deleted
	ready bool // connectable without pairing (local, or a credential here)
}

// sidebarScope is read-only. Only an explicit daemon selection moves the
// project header, RECENTS, the footer and their actions to another host.
func (m *Model) sidebarScope() *daemonScope {
	if m.workspace != nil {
		return m.workspace
	}
	return m.currentScope()
}

func (m *Model) currentScope() *daemonScope {
	return &daemonScope{
		key: m.daemonKey(), url: m.daemonURL, local: m.opts.DaemonLocal, info: m.info, tabs: m.tabs, cur: m.cur,
		cwd: m.opts.Cwd, launchCwd: m.launchCwd, localCwd: m.localCwd, needCwd: m.needCwd,
		recent: m.recent, recentPages: m.recentPages, projects: m.projects, selected: m.selected,
		running: m.running, hidden: m.hidden, dirs: m.dirs, skew: m.skew,
		projectsKnown: m.projectsKnown, askedSetup: m.askedSetup,
		startup: m.startup, startupHistory: m.startupHistory,
		summaryByID:   m.summaryByID,
		historyOffset: m.side.historyOffset,
		visited:       m.visited, openedLive: m.openedLive, closedLive: m.closedLive,
	}
}

func (m *Model) parkScope() *daemonScope {
	s := m.currentScope()
	s.recentPages.cancel()
	s.cards = make(map[*tab]parkedCard)
	s.tabs = slices.Concat(s.tabs, m.summaries)
	for _, t := range m.summaries {
		card := m.summaryCard(*t.summary)
		card.backendLabel = m.cardBackendLabel(t, card.backend)
		s.cards[t] = card
	}
	for _, t := range m.listedTabs() {
		id := m.cardBackend(t)
		s.cards[t] = parkedCard{title: m.tabName(t), status: m.cardStatus(t), backend: id, backendLabel: m.cardBackendLabel(t, id), started: t.runStarted()}
	}
	return s
}

func (m *Model) loadScope(s *daemonScope) {
	m.daemonURL, m.opts.DaemonLocal, m.info = s.url, s.local, s.info
	m.tabs, m.summaries, m.cur = nil, nil, s.cur
	for _, t := range s.tabs {
		if t.summary != nil {
			m.summaries = append(m.summaries, t)
		} else {
			m.tabs = append(m.tabs, t)
		}
	}
	m.opts.Cwd, m.launchCwd, m.localCwd, m.needCwd = s.cwd, s.launchCwd, s.localCwd, s.needCwd
	m.recent, m.recentPages = s.recent, s.recentPages
	m.recentPages.cancel()
	m.projects, m.selected = s.projects, s.selected
	m.running, m.dirs, m.skew = s.running, s.dirs, s.skew
	m.hidden = s.hidden
	m.summaryByID = s.summaryByID
	m.projectsKnown, m.askedSetup = s.projectsKnown, s.askedSetup
	m.startup, m.startupHistory = s.startup, s.startupHistory
	m.side.historyOffset = s.historyOffset
	m.visited, m.openedLive, m.closedLive = s.visited, s.openedLive, s.closedLive
	if s.watchOnly {
		// Give the first foreground visit the usual unlisted draft.
		// activateCard may select one of the live rows immediately after.
		m.cur = m.addTab("")
		m.cur.home = true
	}
}

// freshScope starts a daemon never visited in this run: one draft, no
// project yet. Its directory is chosen from daemon.info (adoptCwd).
func (m *Model) freshScope(local bool, url string) {
	m.loadScope(&daemonScope{url: url, local: local, needCwd: true, startup: true})
	m.cur = m.addTab("")
	m.cur.home = true
}

// resetDaemonViews forgets what described the previous connection's daemon.
// Version counters stay monotonic so no late reply matches.
func (m *Model) resetDaemonViews() {
	m.git = gitState{version: m.git.version}
	m.usageHover = usageHoverState{seq: m.usageHover.seq}
	m.speeds, m.speedSetting = nil, nil
	m.previews = map[string]*proto.ModelsPreviewResult{}
	m.dash = dashState{version: m.dash.version, gitVersion: m.dash.gitVersion}
	m.picker, m.form = nil, nil
	m.closeInspector()
	m.choice = 0
	m.sel = mouseSelection{}
	m.side.tooltip = nil
	m.side.pluginOffset = 0
	m.historyVersion++
	m.invalidateViews()
}

// adoptCwd gives a fresh daemon its project directory once daemon.info is
// known, by the startup rules: this machine's daemon uses the client's
// working directory; a remote one its default, with the client's directory
// only as a hint to find a project.
func (m *Model) adoptCwd() {
	if !m.needCwd {
		return
	}
	m.needCwd = false
	cwd, hint := m.info.DefaultCwd, m.opts.WorkDir
	if m.opts.DaemonLocal && m.opts.WorkDir != "" {
		cwd, hint = m.opts.WorkDir, ""
	}
	m.launchCwd, m.localCwd = cwd, hint
	m.setDraftCwd(cwd)
}

// daemonLabel names the current daemon in notices.
func (m *Model) daemonLabel() string {
	if n := line(m.daemonAliases[m.daemonKey()]); n != "" {
		return n
	}
	if n := line(m.info.Hostname); n != "" {
		return n
	}
	if n := hostPort(m.daemonURL); n != "" && !m.opts.DaemonLocal {
		return n
	}
	return m.tr("this machine", "本机")
}

// connectFailed handles a failed dial. A remote daemon refusing the device
// credential stops the retries (a revoked pairing does not come back; this
// machine's daemon is rediscovered on every attempt); anything else keeps
// retrying with backoff. A switch reports its failure once.
func (m *Model) connectFailed(err error) tea.Cmd {
	m.afterConnect = nil
	if errors.Is(err, client.ErrUnauthorized) && !m.opts.DaemonLocal {
		m.link.authFailed, m.link.switching = true, false
		m.visited = false
		// A refusal is unauthenticated. Keep the credential and startup
		// dialer until the user explicitly replaces or removes the pairing.
		return m.warn(m.tr("The daemon refused this device's pairing · pair again (mogud --pair on the host), or switch daemons from the bottom-left menu",
			"连接认证被拒绝，请重新配对（在主机运行 mogud --pair），或从左下角切换 daemon"))
	}
	if m.link.switching && !m.link.warned {
		m.link.warned = true
		m.warn(fmt.Sprintf(m.tr("Cannot connect to %s · retrying; switch daemons from the bottom-left menu",
			"无法连接 %s · 正在重试；可从左下角切换到其他 daemon"), m.daemonLabel()))
	}
	return m.reconnect()
}

// switchDaemon makes the daemon key current and dials it at once. The old
// connection's state is cleaned up as on a disconnect, then parked.
func (m *Model) switchDaemon(key string, local bool, url string, dial Dialer) tea.Cmd {
	old := m.daemonKey()
	if old != "" && key != old {
		if m.workspace != nil {
			m.workspace.historyOffset = m.side.historyOffset
		}
		m.workspace = nil
		// Capture titles and state before disconnect clears ready flags.
		m.parked[old] = m.parkScope()
	}
	m.dropConnection()
	var resume tea.Cmd
	if key != old {
		m.stopWatch(key)
		// --session and --continue were for the daemon the client started on.
		m.opts.File, m.opts.Continue = "", false
		if s := m.parked[key]; s != nil {
			delete(m.parked, key)
			m.loadScope(s)
		} else {
			m.freshScope(local, url)
		}
		m.resetDaemonViews()
		if s := m.parked[old]; s != nil && s.visited && !m.manualPump {
			resume = m.startWatch(s.item(), 0)
		}
	}
	m.dial = dial
	m.link = daemonLink{switching: true, chatOnly: m.workspace != nil}
	m.retry, m.attempts = 0, 0
	return tea.Batch(m.reconnect(), resume)
}

// followChat reuses the normal connection-generation fence and reattachment
// logic. Only the tab's owner changes; the sidebar stays on the chosen
// workspace even across A -> B -> C -> A.
func (m *Model) followChat(it daemonItem) tea.Cmd {
	workspace := m.sidebarScope().key
	offset, choice := m.side.historyOffset, m.choice
	cmd := m.useDaemon(it)
	if m.daemonKey() == it.key {
		m.workspace = m.parked[workspace]
		m.side.historyOffset, m.choice = offset, choice
		m.link.chatOnly = true
	}
	return cmd
}

// Workspace actions must run through the workspace's own client. Restore
// its tabs before making a draft; for requests and dialogs, also wait for
// connection setup. A failed or superseded dial drops the action.
func (m *Model) inWorkspace(connected bool, run func() tea.Cmd) tea.Cmd {
	m.afterConnect = nil
	if m.workspace == nil {
		return run()
	}
	s := m.workspace
	cmd := m.followChat(s.item())
	if m.daemonKey() != s.key {
		return cmd // pairing required, no fallback to the conversation's host
	}
	if connected {
		m.afterConnect = run
		return cmd
	}
	return tea.Batch(cmd, run())
}

// dialerFor finds how to reach a daemon of the menu: this machine's daemon
// by local discovery; a remote one with the startup credential or the
// saved pairing for this address. found is false when
// the daemon must be paired first; dial is nil when this client cannot
// switch (no Options.Connect).
func (m *Model) dialerFor(it daemonItem) (dial Dialer, found bool, err error) {
	if it.key == m.startKey && m.startDial != nil {
		return m.startDial, true, nil
	}
	target := DaemonTarget{Local: it.local}
	if !it.local {
		target.URL = it.url
		if target.Token, err = config.SavedDaemonToken(it.url); err != nil || !client.ValidDeviceCredential(target.Token) {
			return nil, false, err
		}
	}
	if m.opts.Connect == nil {
		return nil, true, nil
	}
	return m.opts.Connect(target), true, nil
}

// promoteChat makes the current chat host the foreground workspace.
func (m *Model) promoteChat() {
	m.workspace.historyOffset = m.side.historyOffset
	m.workspace = nil
	m.side.historyOffset = 0
	m.side.pluginOffset = 0
	m.side.tooltip = nil
	m.link.chatOnly = false
}

// useDaemon switches to a menu entry, or opens the pairing form when this
// client has no credential for it.
func (m *Model) useDaemon(it daemonItem) tea.Cmd {
	if m.workspace != nil && it.key == m.daemonKey() {
		m.promoteChat()
		if m.conn != nil {
			if err := config.SaveLastDaemon(m.daemonURL, m.opts.DaemonLocal); err != nil {
				return m.warn(m.tr("Could not remember this daemon", "无法记住此 daemon"))
			}
		}
		return nil
	}
	if w := m.watches[it.key]; w != nil && w.refused {
		m.openPairForm(it.url, m.tr("Pair again to connect", "请重新配对以连接"))
		return nil
	}
	dial, found, err := m.dialerFor(it)
	switch {
	case err != nil:
		return m.warn(m.tr("Saved device credentials could not be read", "无法读取已保存的设备凭据"))
	case !found:
		m.openPairForm(it.url, m.tr("No device credential remembered here: run mogud --pair on the host and pair again.",
			"本机未记住该 daemon 的设备凭据：请在主机运行 mogud --pair 后重新配对。"))
		return nil
	case dial == nil:
		return m.warn(m.tr("Switching daemons is not available in this client", "此客户端不支持切换 daemon"))
	}
	return m.switchDaemon(it.key, it.local, it.url, dial)
}

// Build the menu once. A startup flag can connect a host in this run,
// but only a saved pairing can opt it into future background connections.
func (m *Model) daemonItems(st *daemonMenu, saved []string) []daemonItem {
	workspace := m.sidebarScope()
	cur := workspace.key
	var out []daemonItem
	seen := map[string]bool{cur: true}
	add := func(it daemonItem) {
		if it.key == "" || seen[it.key] {
			return
		}
		seen[it.key] = true
		out = append(out, it)
	}
	if !workspace.local && (m.opts.DaemonLocal || m.startKey == config.LocalDaemonAliasKey || m.parked[config.LocalDaemonAliasKey] != nil || st.followed[config.LocalDaemonAliasKey] ||
		(m.opts.LocalAddress != nil && m.opts.LocalAddress() != "")) {
		add(daemonItem{key: config.LocalDaemonAliasKey, local: true, ready: true})
	}
	tokensOK := true
	for _, u := range saved {
		k := config.DaemonAliasKey(u, false)
		if k == "" || seen[k] && k != cur {
			continue
		}
		if tokensOK {
			tok, err := config.SavedDaemonToken(u)
			if err != nil {
				tokensOK = false
			}
			st.paired[k] = client.ValidDeviceCredential(tok) && client.AddressAllowed(u)
		}
		if m.sameEndpoint(u) {
			continue
		}
		ready := st.paired[k] || k == m.startKey && m.startDial != nil
		// The current chat connection cannot be deleted under an active tab.
		add(daemonItem{key: k, url: u, saved: k != m.daemonKey(), ready: ready || k == m.daemonKey()})
	}
	if m.workspace != nil {
		add(daemonItem{key: m.daemonKey(), url: m.daemonURL, local: m.opts.DaemonLocal, ready: true})
	}
	if !tokensOK {
		m.warn(m.tr("Saved device credentials could not be read", "无法读取已保存的设备凭据"))
	}
	if m.startKey != config.LocalDaemonAliasKey && (m.startDial != nil || m.watches[m.startKey] != nil) {
		add(daemonItem{key: m.startKey, url: m.startURL, ready: true})
	}
	return out
}
