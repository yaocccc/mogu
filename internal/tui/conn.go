package tui

import (
	"context"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
)

type retryMsg struct {
	gen  uint64
	c    *client.Client
	info proto.DaemonInfo
	err  error
}
type wireMsg struct {
	gen uint64
	client.Message
	closed bool
}
type localFailure struct {
	gen uint64
	req request
	err error
}
type delayedHistory struct{ gen, version uint64 }

// request tags an ordered call; its response is handled in receive.go in
// wire order with patches. Fields beyond method/session are follow-up context.
type request struct {
	preview                  *imagePreview // one fs.preview click, not just a tab or path
	activeCache              map[string]int64
	titleTabs                map[string]int      // logical ID -> requesting tab
	cursor                   string              // history page requested by the sidebar or resume picker
	input                    *proto.PromptParams // frozen input while binding an imported Pi selection
	method, session, draft   string
	tab                      int // local tab the request belongs to, if any
	version                  uint64
	pluginSeq                uint64
	action                   string // follow-up behaviour, e.g. "picker", "cycle"
	file, cwd, logicalID, op string
	epoch                    uint64
	model                    string // selected route for the model list, or session/model key for levels
	thinkingKey, thinking    string // explicit choice to remember after successful route selection
	step                     int
	force, deleteAll         bool
}

// sentMsg reports how many ordered responses a sequence produced.
type sentMsg struct{ n int }

// step is one call of a sequence.
type step struct {
	r request
	p any
}

// seq sends calls one after another on one goroutine, so the daemon sees
// them in order, and stops at the first daemon error (that response still
// arrives through receive like any other).
func (m *Model) seq(steps ...step) tea.Cmd {
	if m.conn == nil {
		return m.warn(m.tr("Not connected to the daemon · request not sent", "未连接 daemon · 请求未发送"))
	}
	// Single requests capture the tab's binding. Multi-step legacy sends
	// retain the supplied tags and report how many replies to expect.
	single := len(steps) == 1
	if single {
		if t := m.requestTab(steps[0].r); t != nil {
			steps[0].r.epoch = t.epoch
		}
	}
	c, gen, life := m.conn, m.generation, m.ctx
	return func() tea.Msg {
		sent := 0
		for _, s := range steps {
			timeout := 45 * time.Second
			if s.r.method == proto.MethodSessionCompact {
				// The daemon waits for the native compaction turn to finish.
				timeout = 6 * time.Minute
			}
			ctx, cancel := context.WithTimeout(life, timeout)
			failed, err := c.OrderedFailed(ctx, s.r.method, s.p, s.r)
			cancel()
			if single {
				if err != nil {
					return localFailure{gen, s.r, err}
				}
				return nil
			}
			if err != nil {
				return tea.BatchMsg{func() tea.Msg { return sentMsg{sent} }, func() tea.Msg { return localFailure{gen, s.r, err} }}
			}
			sent++
			if failed {
				break
			}
		}
		return sentMsg{sent}
	}
}

const (
	actCycle  = "cycle"
	actResume = "resume"
)

func (m *Model) call(r request, p any) tea.Cmd {
	return m.seq(step{r, p})
}

func (m *Model) next() tea.Cmd {
	c, gen, ctx := m.conn, m.generation, m.ctx
	if c == nil || m.manualPump {
		return nil
	}
	return func() tea.Msg {
		select {
		case msg, ok := <-c.Events():
			return wireMsg{gen, msg, !ok}
		case <-ctx.Done():
			return nil
		}
	}
}

func (m *Model) bootstrap() tea.Cmd {
	if m.beginNegotiation() {
		return tea.Batch(m.next(), m.negotiate())
	}
	return tea.Batch(m.next(), m.bootRequests())
}

func (m *Model) bootRequests() tea.Cmd {
	var action tea.Cmd
	if ready := m.afterConnect; ready != nil {
		m.afterConnect = nil
		action = ready()
	}
	return tea.Batch(m.call(request{method: proto.MethodSessionsLive}, nil), m.call(request{method: proto.MethodProjectsList}, nil), m.requestFast(), action)
}

// requestDirs refreshes the recent project directories (project count).
func (m *Model) requestDirs() tea.Cmd {
	return m.call(request{method: proto.MethodSessionsDirs}, proto.DirsParams{Limit: 50})
}

const sessionPageSize = 20

func (m *Model) history() tea.Cmd {
	return m.loadRecent(nil, "")
}

func (m *Model) refreshLater() tea.Cmd {
	m.historyVersion++
	g, v := m.generation, m.historyVersion
	return tea.Tick(140*time.Millisecond, func(time.Time) tea.Msg { return delayedHistory{g, v} })
}

func (m *Model) reconnect() tea.Cmd {
	g, dial, life, delay := m.generation, m.dial, m.ctx, m.retry
	m.retry = min(8*time.Second, max(250*time.Millisecond, m.retry*2))
	m.retryAt = time.Now().Add(delay)
	m.attempts++
	return func() tea.Msg {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-life.Done():
			return nil
		case <-timer.C:
		}
		ctx, cancel := context.WithTimeout(life, 8*time.Second)
		defer cancel()
		c, info, err := dial(ctx)
		if c != nil {
			stop := context.AfterFunc(life, c.Close)
			go func() { <-c.Done(); stop() }()
		}
		return retryMsg{g, c, info, err}
	}
}

func (m *Model) disconnected() tea.Cmd {
	m.dropConnection()
	return m.reconnect()
}

// dropConnection closes the connection and forgets what its replies would
// have answered: from here on every message of it is stale (generation).
// An unacknowledged send is kept apart from subsequent typing.
func (m *Model) dropConnection() {
	if p := m.preview; p != nil && p.fetching {
		p.fetching = false
		p.failed = true
	}
	if m.conn != nil {
		m.conn.Close()
	}
	m.conn = nil
	m.recentPages.cancel()
	m.info.PluginBindings = nil
	m.setPluginCommands(nil)
	m.previews = map[string]*proto.ModelsPreviewResult{}
	m.generation++
	m.afterConnect = nil
	m.hidden = nil
	m.dropModals(func(p *popup) bool { return true })
	m.answered = map[string]bool{}
	m.fastSetting = false
	m.childDisconnected()
	uncertain, forking, plugin := false, false, false
	for _, t := range m.tabs {
		if r := t.pendingPlugin; r != nil && t.finishPlugin(*r) {
			plugin = true
			if t.pluginDraftUnchanged(*r) {
				t.setDraft(r.draft)
			}
		}
		forking = forking || t.forking
		t.forking = false // its reply never arrives; not resent
		// Replies of the old connection never arrive: the panel starts over.
		t.footer = footerPanel{}
		t.deferred, t.historyAnchor = nil, nil
		uncertain = uncertain || t.sending
		t.ready = false
		t.oldSession = ""
		t.subscribing, t.opening, t.commandsLoading = false, false, false
		if t.comp.kind == '@' {
			t.comp = completion{}
		}
		m.detachInput(t)
		t.dirty = true
	}
	m.logical, m.routes, m.negotiating, m.reattach = false, false, false, false
	if uncertain {
		m.warn(m.tr("Disconnected before receipt · not resent · ", "回执前断线 · 未自动重发 · ") + m.keyLabel("mogu.session.pending"))
	} else if forking {
		m.warn(m.tr("Disconnected from the daemon · the fork result is unknown and was not retried; check the history list", "与 daemon 断开 · 分叉结果未知，未自动重试；请查看历史列表"))
	} else if plugin {
		m.warn(m.tr("Disconnected · plugin result unknown, not retried", "连接断开 · 插件结果未知，未重试"))
	}
}

// retried reattaches every tab. After a daemon restart all handles are gone:
// tabs with a file are reopened by it, the rest stay as drafts. Order, focus,
// drafts and scrolling are kept either way.
func (m *Model) retried(v retryMsg) tea.Cmd {
	if v.gen != m.generation {
		if v.c != nil {
			v.c.Close()
		}
		return nil
	}
	if v.err != nil {
		return m.connectFailed(v.err)
	}
	restarted := m.info.PID != 0 && (v.info.StartedAt != m.info.StartedAt || v.info.PID != m.info.PID)
	// Transcript revisions are local to one daemon lifetime. An unknown
	// lifetime cannot justify an unchanged response from a new connection.
	if restarted || m.info.PID == 0 || m.info.StartedAt == 0 {
		for w := range m.childPages {
			w.revision = 0
		}
	}
	m.conn, m.retry, m.attempts = v.c, 250*time.Millisecond, 0
	m.setInfo(v.info)
	m.rememberDaemon(v.c)
	m.visited = true
	m.adoptCwd()
	switched, chatOnly := m.link.switching, m.link.chatOnly
	m.link = daemonLink{}
	if restarted {
		// Revisions start over and old handles can be reused.
		m.dashboardForget()
		m.closedLive = nil
		for _, t := range m.summaries {
			t.session = ""
			t.summary.Session = ""
		}
	}
	if !chatOnly || restarted {
		m.running = nil
	}
	negotiating := m.beginNegotiation()
	var cmds []tea.Cmd
	lostDrafts := false
	for _, t := range m.tabs {
		switch {
		case negotiating:
			// Defer all reads until we know how this daemon identifies sessions.
			if restarted || t.logicalID != "" {
				t.session, t.ready = "", false
			}
		case restarted && t.session != "":
			lostDrafts = lostDrafts || t.file == ""
			cmds = append(cmds, m.lostQuiet(t))
		default:
			cmds = append(cmds, m.attachTab(t))
		}
	}
	switch {
	case lostDrafts:
		m.warn(m.tr("The daemon restarted · unsaved sessions were kept as drafts; the others were reopened", "daemon 已重启 · 未保存的会话已保留为草稿，其余会话已重新打开"))
	case chatOnly:
		// Active only changed the displayed chat, not the workspace.
	case switched:
		m.notice(fmt.Sprintf(m.tr("Switched to %s", "已切换到 %s"), m.daemonLabel()))
	case !negotiating && restarted:
		m.notice(m.tr("The daemon restarted · sessions reopened", "daemon 已重启 · 已重新打开会话"))
	case !negotiating:
		m.notice(m.tr("Reconnected to the daemon", "已重新连接 daemon"))
	}
	if switched && !chatOnly {
		if err := config.SaveLastDaemon(m.daemonURL, m.opts.DaemonLocal); err != nil {
			m.warn(m.tr("Could not remember this daemon", "无法记住此 daemon"))
		}
	}
	if negotiating {
		m.reattach = true
		return tea.Batch(m.next(), m.negotiate())
	}
	return tea.Batch(append(cmds, m.bootstrap())...)
}

func (m *Model) attachTab(t *tab) tea.Cmd {
	if t.session != "" {
		return m.subscribe(t)
	}
	return m.reopen(t)
}

// lostQuiet is lost without the per-tab toast.
func (m *Model) lostQuiet(t *tab) tea.Cmd {
	t.inlineDialog = inlineDialog{}
	m.detachInput(t)
	t.session, t.ready, t.subscribing, t.dirty = "", false, false, true
	if t.file != "" || t.logicalID != "" {
		return m.reopen(t)
	}
	t.snapshot = proto.Snapshot{}
	return nil
}
