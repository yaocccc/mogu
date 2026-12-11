package tui

import (
	"context"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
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
	method, session, draft string
	tab                    int // local tab the request belongs to, if any
	version                uint64
	action                 string // follow-up behaviour, e.g. "picker", "cycle"
	file, cwd              string
	model                  string // model panel: session and model the levels are for
	step                   int
	force                  bool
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
		m.warn(m.tr("Not connected to the daemon · request not sent", "未连接 daemon · 请求未发送"))
		return nil
	}
	c, gen, life := m.conn, m.generation, m.ctx
	return func() tea.Msg {
		sent := 0
		for _, s := range steps {
			ctx, cancel := context.WithTimeout(life, 45*time.Second)
			failed, err := c.OrderedFailed(ctx, s.r.method, s.p, s.r)
			cancel()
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
	if m.conn == nil {
		m.warn(m.tr("Not connected to the daemon · request not sent", "未连接 daemon · 请求未发送"))
		return nil
	}
	c, gen, life := m.conn, m.generation, m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(life, 45*time.Second)
		defer cancel()
		if err := c.Ordered(ctx, r.method, p, r); err != nil {
			return localFailure{gen, r, err}
		}
		return nil
	}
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
	return tea.Batch(m.next(), m.call(request{method: proto.MethodSessionsLive}, nil), m.call(request{method: proto.MethodProjectsList}, nil), m.requestUsage(), m.requestFast())
}

// requestDirs refreshes the recent project directories (project count).
func (m *Model) requestDirs() tea.Cmd {
	return m.call(request{method: proto.MethodSessionsDirs}, proto.DirsParams{Limit: 50})
}

func (m *Model) history() tea.Cmd {
	return m.call(request{method: proto.MethodSessionsList, version: m.historyVersion, cwd: m.opts.Cwd}, proto.SessionsListParams{Cwd: m.opts.Cwd, Limit: 200})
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
// Drafts of prompts whose result is unknown are restored and said so.
func (m *Model) dropConnection() {
	if m.conn != nil {
		m.conn.Close()
	}
	m.conn = nil
	m.generation++
	m.dropModals(func(p *popup) bool { return true })
	m.answered = map[string]bool{}
	m.fastSetting = false
	m.workerDisconnected()
	uncertain, forking := false, false
	for _, t := range m.tabs {
		forking = forking || t.forking
		t.forking = false // its reply never arrives; not resent
		// Replies of the old connection never arrive: the panel starts over.
		t.footer = footerPanel{}
		t.historyRead, t.historyAnchor = nil, nil
		uncertain = uncertain || t.sending
		t.ready = false
		t.subscribing, t.opening = false, false
		if t.sending && t.echo != nil {
			t.restoreDraft(t.echo.draft, t.echo.images)
		}
		if t.creating {
			t.creating = false // no handle was bound; still a draft
		}
		t.sending = false
		t.echo = nil
		t.dirty = true
	}
	if uncertain {
		m.warn(m.tr("Disconnected from the daemon · the prompt result is unknown; the draft was kept and not resent", "与 daemon 断开 · 提示词结果未知，草稿已保留，未自动重发"))
	} else if forking {
		m.warn(m.tr("Disconnected from the daemon · the fork result is unknown and was not retried; check the history list", "与 daemon 断开 · 分叉结果未知，未自动重试；请查看历史列表"))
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
	m.conn, m.retry, m.attempts = v.c, 250*time.Millisecond, 0
	m.setInfo(v.info)
	m.rememberDaemon(v.c)
	m.adoptCwd()
	switched := m.link.switching
	m.link = daemonLink{}
	if restarted {
		m.dashboardForget() // another daemon: its revisions start over
	}
	m.running = nil
	var cmds []tea.Cmd
	lostDrafts := 0
	for _, t := range m.tabs {
		if !restarted {
			if t.session != "" {
				cmds = append(cmds, m.subscribe(t))
			} else {
				cmds = append(cmds, m.reopen(t))
			}
			continue
		}
		if t.session == "" {
			cmds = append(cmds, m.reopen(t))
			continue
		}
		if t.file == "" {
			lostDrafts++
		}
		cmds = append(cmds, m.lostQuiet(t))
	}
	switch {
	case switched:
		m.notice(fmt.Sprintf(m.tr("Switched to %s", "已切换到 %s"), m.daemonLabel()))
		if lostDrafts > 0 {
			m.warn(m.tr("The daemon restarted · unsaved sessions were kept as drafts; the others were reopened", "daemon 已重启 · 未保存的会话已保留为草稿，其余会话已重新打开"))
		}
	case restarted && lostDrafts > 0:
		m.warn(m.tr("The daemon restarted · unsaved sessions were kept as drafts; the others were reopened", "daemon 已重启 · 未保存的会话已保留为草稿，其余会话已重新打开"))
	case restarted:
		m.notice(m.tr("The daemon restarted · sessions reopened", "daemon 已重启 · 已重新打开会话"))
	default:
		m.notice(m.tr("Reconnected to the daemon", "已重新连接 daemon"))
	}
	return tea.Batch(append(cmds, m.bootstrap())...)
}

// lostQuiet is lost without the per-tab toast.
func (m *Model) lostQuiet(t *tab) tea.Cmd {
	if t.file != "" {
		t.session, t.ready, t.subscribing, t.dirty = "", false, false, true
		return m.reopen(t)
	}
	t.session, t.ready, t.subscribing, t.dirty = "", false, false, true
	t.snapshot = proto.Snapshot{}
	return nil
}
