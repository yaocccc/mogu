package tui

import (
	"errors"
	"fmt"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
)

// Switching daemons from the daemon menu (popup_daemon.go). One TUI holds
// one connection: choosing another daemon closes the current connection
// (its daemon keeps running its sessions; a disconnect is not an
// unsubscribe) and dials the chosen one at once. Everything that belongs to
// a daemon (tabs with their drafts, focus and scroll, the project selection,
// the info used to detect a restart) is parked by alias key and restored on
// the way back, where the tabs are reattached like after a reconnect. What
// only describes the connection (running sessions, usage, the dashboard,
// git, model previews, open panels) starts over. Messages of the old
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
	warned     bool // the switch's connection failure was reported once
	authFailed bool // the daemon refused the credential: retries stopped
}

// daemonScope is what a daemon parks while another one is current.
type daemonScope struct {
	url                       string
	local                     bool
	info                      proto.DaemonInfo
	tabs                      []*tab
	cur                       *tab
	cwd, launchCwd, localCwd  string
	needCwd                   bool
	recent                    []proto.SessionSummary
	projects                  []proto.Project
	selected                  proto.ProjectRef
	projectsKnown, askedSetup bool
	startup, startupHistory   bool
	historyOffset, openOffset int
	viaStart                  bool // dialed with the startup dialer
}

// daemonItem is a daemon the menu offers besides the current one.
type daemonItem struct {
	key   string // alias key ("local" for this machine's daemon)
	url   string // remote address; "" for this machine's daemon
	local bool
	saved bool // a saved address: it can be deleted
	ready bool // connectable without pairing (local, or a credential here)
}

func (m *Model) parkScope() *daemonScope {
	return &daemonScope{
		url: m.daemonURL, local: m.opts.DaemonLocal, info: m.info, tabs: m.tabs, cur: m.cur,
		cwd: m.opts.Cwd, launchCwd: m.launchCwd, localCwd: m.localCwd, needCwd: m.needCwd,
		recent: m.recent, projects: m.projects, selected: m.selected,
		projectsKnown: m.projectsKnown, askedSetup: m.askedSetup,
		startup: m.startup, startupHistory: m.startupHistory,
		historyOffset: m.side.historyOffset, openOffset: m.side.openOffset,
	}
}

func (m *Model) loadScope(s *daemonScope) {
	m.daemonURL, m.opts.DaemonLocal, m.info, m.skew = s.url, s.local, s.info, 0
	m.tabs, m.cur = s.tabs, s.cur
	m.opts.Cwd, m.launchCwd, m.localCwd, m.needCwd = s.cwd, s.launchCwd, s.localCwd, s.needCwd
	m.recent, m.projects, m.selected = s.recent, s.projects, s.selected
	m.projectsKnown, m.askedSetup = s.projectsKnown, s.askedSetup
	m.startup, m.startupHistory = s.startup, s.startupHistory
	m.side.historyOffset, m.side.openOffset = s.historyOffset, s.openOffset
}

// freshScope starts a daemon never visited in this run: one draft, no
// project yet. Its directory is chosen from daemon.info (adoptCwd).
func (m *Model) freshScope(local bool, url string) {
	m.daemonURL, m.opts.DaemonLocal, m.info, m.skew = url, local, proto.DaemonInfo{}, 0
	m.tabs, m.cur = nil, nil
	m.cur = m.addTab("")
	m.opts.Cwd, m.launchCwd, m.localCwd, m.needCwd = "", "", "", true
	m.recent, m.projects, m.selected = nil, nil, proto.ProjectRef{}
	m.projectsKnown, m.askedSetup = false, false
	m.startup, m.startupHistory = true, false
	m.side.historyOffset, m.side.openOffset = 0, 0
}

// resetDaemonViews forgets what described the previous connection's daemon.
// Version counters stay monotonic so no late reply matches.
func (m *Model) resetDaemonViews() {
	m.running, m.dirs, m.usage = nil, nil, nil
	m.openedLive = false
	m.git = gitState{version: m.git.version}
	m.usageHover = usageHoverState{seq: m.usageHover.seq}
	m.fast, m.fastSetting = proto.FastState{}, false
	m.previews = map[string]*proto.ModelsPreviewResult{}
	m.dash = dashState{version: m.dash.version, gitVersion: m.dash.gitVersion}
	m.picker, m.form = nil, nil
	m.closeInspector()
	m.choice = 0
	m.sel = mouseSelection{}
	m.side.tooltip = nil
	m.historyVersion++
	for _, t := range m.tabs {
		t.dirty = true
	}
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
	m.opts.Cwd, m.launchCwd, m.localCwd = cwd, cwd, hint
	for _, t := range m.tabs {
		if t.draftOnly() {
			t.cwd = cwd
		}
	}
}

// daemonLabel names the current daemon in notices.
func (m *Model) daemonLabel() string {
	if n := m.daemonName(); n != "" {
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
	if errors.Is(err, client.ErrUnauthorized) && !m.opts.DaemonLocal {
		m.link.authFailed, m.link.switching = true, false
		delete(m.memCreds, m.daemonKey())
		if m.viaStart {
			m.startDial = nil // its credential is refused; a new pairing replaces it
		}
		m.warn(m.tr("The daemon refused this device's pairing · pair again (mogud --pair on the host), or switch daemons from the bottom-left menu",
			"配对已失效，请重新配对（在主机运行 mogud --pair），或从左下角切换 daemon"))
		return nil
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
func (m *Model) switchDaemon(key string, local bool, url string, dial Dialer, viaStart bool) tea.Cmd {
	m.dropConnection()
	if key != m.daemonKey() {
		if old := m.daemonKey(); old != "" {
			m.parked[old] = m.parkScope()
		}
		// --session and --continue were for the daemon the client started on.
		m.opts.File, m.opts.Continue = "", false
		if s := m.parked[key]; s != nil {
			delete(m.parked, key)
			m.loadScope(s)
		} else {
			m.freshScope(local, url)
		}
		m.resetDaemonViews()
	}
	m.dial, m.viaStart = dial, viaStart
	m.link = daemonLink{switching: true}
	m.retry, m.attempts = 0, 0
	return m.reconnect()
}

// dialerFor finds how to reach a daemon of the menu: this machine's daemon
// by local discovery; a remote one with a credential paired in this run,
// the startup credential, or the one remembered here. found is false when
// the daemon must be paired first; dial is nil when this client cannot
// switch (no Options.Connect).
func (m *Model) dialerFor(it daemonItem) (dial Dialer, viaStart, found bool, err error) {
	if it.key == m.startKey && m.startDial != nil && (it.local || m.memCreds[it.key] == "") {
		return m.startDial, true, true, nil
	}
	if it.local {
		if m.opts.Connect == nil {
			return nil, false, true, nil
		}
		return m.opts.Connect(DaemonTarget{Local: true}), false, true, nil
	}
	token := m.memCreds[it.key]
	if token == "" {
		if token, err = config.SavedDaemonToken(it.url); err != nil {
			return nil, false, false, err
		}
	}
	if token == "" {
		return nil, false, false, nil
	}
	if m.opts.Connect == nil {
		return nil, false, true, nil
	}
	return m.opts.Connect(DaemonTarget{URL: it.url, Token: token}), false, true, nil
}

// useDaemon switches to a menu entry, or opens the pairing form when this
// client has no credential for it.
func (m *Model) useDaemon(it daemonItem) tea.Cmd {
	dial, viaStart, found, err := m.dialerFor(it)
	switch {
	case err != nil:
		m.warn(m.tr("Saved device credentials could not be read", "无法读取已保存的设备凭据"))
		return nil
	case !found:
		m.openPairForm(it.url, m.tr("No device credential remembered here: run mogud --pair on the host and pair again.",
			"本机未记住该 daemon 的设备凭据：请在主机运行 mogud --pair 后重新配对。"))
		return nil
	case dial == nil:
		m.warn(m.tr("Switching daemons is not available in this client", "此客户端不支持切换 daemon"))
		return nil
	}
	return m.switchDaemon(it.key, it.local, it.url, dial, viaStart)
}

// daemonItems lists the daemons besides the current one: this machine's
// daemon (when there is one), the startup daemon, then the saved
// addresses. Credentials are only checked for presence, never read out.
func (m *Model) daemonItems(saved []string) []daemonItem {
	cur := m.daemonKey()
	var out []daemonItem
	seen := map[string]bool{cur: true}
	add := func(it daemonItem) {
		if it.key == "" || seen[it.key] {
			return
		}
		seen[it.key] = true
		out = append(out, it)
	}
	if !m.opts.DaemonLocal && (m.startKey == config.LocalDaemonAliasKey || m.parked[config.LocalDaemonAliasKey] != nil ||
		(m.opts.LocalAvailable != nil && m.opts.LocalAvailable())) {
		add(daemonItem{key: config.LocalDaemonAliasKey, local: true, ready: true})
	}
	tokensOK := true
	for _, u := range saved {
		k := config.DaemonAliasKey(u, false)
		if k == "" || seen[k] || m.sameEndpoint(u) {
			continue
		}
		ready := m.memCreds[k] != "" || (k == m.startKey && m.startDial != nil)
		if !ready && tokensOK {
			tok, err := config.SavedDaemonToken(u)
			if err != nil {
				tokensOK = false
			}
			ready = tok != ""
		}
		add(daemonItem{key: k, url: u, saved: true, ready: ready})
	}
	if !tokensOK {
		m.warn(m.tr("Saved device credentials could not be read", "无法读取已保存的设备凭据"))
	}
	if m.startKey != config.LocalDaemonAliasKey && m.startDial != nil {
		add(daemonItem{key: m.startKey, url: m.startURL, ready: true})
	}
	return out
}
