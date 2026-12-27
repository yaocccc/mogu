package tui

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// A new workspace connection gets a new state, even for identical keys.
type pluginSurface struct {
	conn  *client.Client
	state *render.DisplayState
}

func (m *Model) pluginState() *render.DisplayState {
	surface := &m.pluginSide
	c := m.pluginConnection()
	if c == nil {
		*surface = pluginSurface{}
		return nil
	}
	if c != surface.conn {
		*surface = pluginSurface{c, &render.DisplayState{}}
	}
	return surface.state
}

type pluginRow struct {
	state *render.DisplayState
	path  string
}

type pluginActionReply struct {
	conn    *client.Client
	rowID   pluginRow
	binding request
	result  proto.PluginRunResult
	err     error
}

// The sidebar belongs to the workspace, even when the chat connection is
// on a different daemon. Never fall back to the chat if its watch is offline.
func (m *Model) pluginConnection() *client.Client {
	if m.workspace != nil {
		if w := m.watches[m.workspace.key]; w != nil && w.online {
			return w.conn
		}
		return nil
	}
	return m.conn
}

// A narrow terminal shows the sidebar only while it has keyboard focus.
// Its plugin rows still accept the mouse in that mode.
func (m *Model) pluginPointerActive() bool {
	return !m.hasOverlay() && !m.resizing() && !m.inspectorFullscreen()
}

func (m *Model) pluginButtonAt(x, y int) (render.PluginButton, bool) {
	l := &m.lay
	if len(l.pluginButtons) == 0 || !m.inSide(x) || !m.pluginPointerActive() {
		return render.PluginButton{}, false
	}
	if _, top, ok := m.usagePopup(); ok && y >= top {
		return render.PluginButton{}, false
	}
	for _, b := range l.pluginButtons {
		if b.Contains(x, y) {
			return b, true
		}
	}
	return render.PluginButton{}, false
}

func (m *Model) clickPluginButton(b render.PluginButton) tea.Cmd {
	c := m.pluginConnection()
	if c == nil {
		return nil
	}
	cards := m.visibleSidebarCards(m.sidebarScope().info.PluginSidebar)
	state := m.pluginState()
	if !b.Published(cards, state, m.opts.Theme) {
		return nil
	}
	if b.Local() {
		state.Activate(b)
		return nil
	}
	rowID := pluginRow{state, b.Path}
	if m.pluginActions[rowID] {
		return nil
	}
	if m.pluginActions == nil {
		m.pluginActions = map[pluginRow]bool{}
	}
	m.pluginActions[rowID] = true
	t := m.cur
	m.pluginSeq++
	r := request{pluginSeq: m.pluginSeq, tab: t.id, session: t.session, cwd: t.cwd, logicalID: t.logicalID, epoch: t.epoch, version: t.editor.Revision()}
	q := proto.PluginActParams{CardID: b.CardID, ActionID: b.ActionID}
	life := m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(life, 5*time.Second)
		defer cancel()
		reply := pluginActionReply{conn: c, rowID: rowID, binding: r}
		reply.err = c.Call(ctx, proto.MethodPluginsAct, q, &reply.result)
		return reply
	}
}

func (m *Model) finishPluginAction(v pluginActionReply) tea.Cmd {
	delete(m.pluginActions, v.rowID)
	if m.pluginConnection() != v.conn {
		return nil
	}
	if v.err != nil {
		return m.warn(m.tr("Plugin action failed or expired · not retried", "插件操作失败或已失效 · 未重试"))
	}
	r, t := v.binding, m.cur
	if v.result.Open != nil && r.pluginSeq == m.pluginSeq && t.id == r.tab && t.epoch == r.epoch && t.session == r.session &&
		t.cwd == r.cwd && t.logicalID == r.logicalID && t.editor.Revision() == r.version {
		m.openPluginView(t, v.result.Open, false)
	}
	if v.result.Editor != "" {
		// A button never clears a draft or inserts into another host's editor.
		if m.conn != v.conn || t.id != r.tab || t.epoch != r.epoch || t.session != r.session || t.cwd != r.cwd || t.logicalID != r.logicalID ||
			t.pendingPlugin != nil || !t.pluginDraftUnchanged(r) {
			return m.warn(m.tr("Plugin result not inserted · draft or session changed", "输入框非空或会话已变更 · 未填入插件结果"))
		}
		if text := render.Clean(v.result.Editor); text != "" {
			if t.unlisted() {
				m.sideFocus = false
			}
			t.editor.ReplaceDraft(text)
		}
	}
	if v.result.Notify != "" {
		return m.notice(v.result.Notify)
	}
	return nil
}
