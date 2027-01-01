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
	group                    string // sidebar group key; empty for status history
	tree                     *draftTree
	delegate                 *delegateDraft // model preview for this editor only
	wake                     *commandWake
	titleTabs                map[string]int // logical ID -> requesting tab
	listID                   uint64         // order among this daemon's index reads
	cursor                   string         // history page requested by the sidebar or resume picker
	input                    *echo          // frozen first input, submitted only after verifying the subscription
	method, session, draft   string
	tab                      int // local tab the request belongs to, if any
	version                  uint64
	pluginSeq                uint64
	action                   string // follow-up behaviour, e.g. "picker", "cycle"
	file, cwd, logicalID, op string
	epoch                    uint64
	model                    string // selected route
	step                     int
	deletion                 *target
	deletePreview            *popup
}

// step holds a submission and its response context.
type step struct {
	r request
	p any
}

func (m *Model) call(r request, p any) tea.Cmd {
	if m.conn == nil {
		return m.warn(m.tr("Not connected to the daemon · request not sent", "未连接 daemon · 请求未发送"))
	}
	if t := m.requestTab(r); t != nil {
		r.epoch = t.epoch
	}
	c, gen, life := m.conn, m.generation, m.ctx
	return func() tea.Msg {
		timeout := 45 * time.Second
		if r.method == proto.MethodWorktreesCreate {
			timeout = 75 * time.Second // daemon allows 60s for creation
		} else if r.method == proto.MethodSessionsDelete {
			params, _ := p.(proto.SessionsDeleteParams)
			if r.cwd != "" || params.DeleteSubagents != "" {
				timeout += time.Minute // allow for worktree removal after deletion
			}
		} else if r.method == proto.MethodSessionCompact {
			// The daemon waits for the native compaction turn to finish.
			timeout = 6 * time.Minute
		}
		ctx, cancel := context.WithTimeout(life, timeout)
		defer cancel()
		if err := c.Ordered(ctx, r.method, p, r); err != nil {
			return localFailure{gen, r, err}
		}
		return nil
	}
}

const (
	actCycle  = "cycle"
	actResume = "resume"
)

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
	return tea.Batch(m.next(), m.bootRequests())
}

func (m *Model) bootRequests() tea.Cmd {
	var action tea.Cmd
	if ready := m.afterConnect; ready != nil {
		m.afterConnect = nil
		action = ready()
	}
	return tea.Batch(m.call(request{method: proto.MethodSessionsLive}, nil), m.call(request{method: proto.MethodProjectsList}, nil), action)
}

// requestDirs refreshes the recent project directories (project count).
func (m *Model) requestDirs() tea.Cmd {
	return m.call(request{method: proto.MethodSessionsDirs}, proto.DirsParams{Limit: 50})
}

const sessionPageSize = 20

func (m *Model) history() tea.Cmd {
	return m.refreshHistory(nil)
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
// Restore unconfirmed input once and keep its ID for read-only reconciliation.
func (m *Model) dropConnection() {
	if m.conn != nil {
		m.conn.Close()
	}
	m.conn = nil
	m.cancelRecent()
	m.setPluginCommands(nil)
	m.previews = map[string]*proto.ModelsPreviewResult{}
	m.generation++
	m.historyVersion++
	m.detachParents()
	m.meterTickPending = false
	m.afterConnect = nil
	// Drop connection-local hides, but not the mask of a cached parent.
	// Its child can still be waiting when we reconnect without the writer.
	hidden := m.hidden
	m.hidden = nil
	for id := range m.parents {
		if hidden[id] {
			m.hideUntilListed(id)
		}
	}
	m.dropModals(func(p *popup) bool { return true })
	if m.form != nil {
		m.form.busy = false
	}
	m.answered = map[string]bool{}
	m.namedDisconnected()
	forking, plugin := false, false
	for _, t := range m.tabs {
		if r := t.pendingPlugin; r != nil && t.finishPlugin(*r) {
			plugin = true
			if t.pluginDraftUnchanged(*r) {
				t.setDraft(r.draft)
			}
		}
		forking = forking || t.forking
		// Replies of the old connection never arrive: the panel starts over.
		t.footer = footerPanel{}
		t.deferred = nil
		if t.sending && t.sendingOp == "" {
			m.notifyDraft(t, levelWarning, m.tr("Disconnected before submission · draft restored, review and send manually", "提交前断线 · 草稿已恢复，请确认后手动发送"))
		}
		t.ready = false
		m.syncOwner(t)
		t.subscribing, t.opening = false, false
		if t.comp.kind == '@' {
			t.comp = completion{}
		}
		m.detachInput(t)
		t.dirty = true
	}
	m.tree = nil
	if m.treeCreate != nil {
		m.treeCreate = nil
		m.treeUnknown()
	} else if forking {
		m.warn(m.tr("Disconnected from the daemon · the fork result is unknown and was not retried; check the history list", "与 daemon 断开 · 分叉结果未知，未自动重试；请查看历史列表"))
	} else if plugin {
		m.warn(m.tr("Disconnected · plugin result unknown, not retried", "连接断开 · 插件结果未知，未重试"))
	}
}

// retried reopens logical tabs and queries receipts without replaying writes.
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
	m.conn, m.retry, m.attempts = v.c, 250*time.Millisecond, 0
	m.setInfo(v.info)
	m.rememberDaemon(v.c)
	m.visited = true
	m.adoptCwd()
	switched, chatOnly := m.link.switching, m.link.chatOnly
	m.link = daemonLink{}
	if restarted {
		// Revisions start over and old handles can be reused.
		m.git.lines = gitLineState{version: m.git.lines.version}
		for _, t := range m.summaries {
			t.session = ""
			t.summary.Session = ""
		}
	}
	if !chatOnly || restarted {
		m.running = nil
	}
	var cmds []tea.Cmd
	lostDrafts := false
	for _, t := range m.tabs {
		if restarted && t.session != "" && t.logicalID == "" {
			// Only a lost handle, not a pending or failed file import, becomes a draft.
			lostDrafts = true
			if t.file != "" {
				t.file = ""
				m.resetView(t)
			}
		}
		if restarted || t.logicalID != "" {
			t.session, t.ready = "", false
		}
		cmds = append(cmds, m.attachTab(t), m.queryOperations(t, false))
	}
	switch {
	case lostDrafts:
		m.warn(m.tr("The daemon restarted · unsaved sessions were kept as drafts; the others were reopened", "daemon 已重启 · 未保存的会话已保留为草稿，其余会话已重新打开"))
	case chatOnly:
		// Active only changed the displayed chat, not the workspace.
	case switched:
		m.notice(fmt.Sprintf(m.tr("Switched to %s", "已切换到 %s"), m.daemonLabel()))
	case restarted:
		m.notice(m.tr("The daemon restarted · sessions reopened", "daemon 已重启 · 已重新打开会话"))
	default:
		m.notice(m.tr("Reconnected to the daemon", "已重新连接 daemon"))
	}
	if switched && !chatOnly {
		if err := config.SaveLastDaemon(m.daemonURL, m.opts.DaemonLocal); err != nil {
			m.warn(m.tr("Could not remember this daemon", "无法记住此 daemon"))
		}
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
	m.syncOwner(t)
	if t.logicalID != "" {
		return m.reopen(t)
	}
	t.snapshot = proto.Snapshot{}
	return nil
}
