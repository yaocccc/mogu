package tui

import (
	"context"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// A workspace can use a different connection from the Dashboard. A new
// connection gets a new state, even if it publishes identical keys.
type pluginSurface struct {
	conn  *client.Client
	state *render.DisplayState
}

func (m *Model) pluginState(side bool, features []string) *render.DisplayState {
	surface := &m.pluginHome
	if side {
		surface = &m.pluginSide
	}
	c := m.pluginConnection(side)
	if c == nil || !slices.Contains(features, proto.FeaturePluginBlocks) {
		*surface = pluginSurface{}
		return nil
	}
	readOnly := !slices.Contains(features, proto.FeaturePluginActions)
	if c != surface.conn || surface.state.ReadOnly != readOnly {
		*surface = pluginSurface{c, &render.DisplayState{ReadOnly: readOnly}}
		if !side {
			m.dash.built = false
		}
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
	sidebar bool
	binding request
	result  proto.PluginRunResult
	err     error
}

// The sidebar belongs to the workspace, even when the chat connection is
// on a different daemon. Never fall back to the chat if its watch is offline.
func (m *Model) pluginConnection(sidebar bool) *client.Client {
	if sidebar && m.workspace != nil {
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
	return m.top() == nil && m.picker == nil && m.form == nil && !m.terminalVisible() && !m.resizing() && !m.inspectorFullscreen()
}

func (m *Model) pluginButtonAt(x, y int) (render.PluginButton, bool) {
	l := &m.lay
	if len(l.pluginButtons) == 0 || !m.pluginPointerActive() {
		return render.PluginButton{}, false
	}
	side := m.inSide(x)
	if side {
		if _, _, top, ok := m.usagePopup(); ok && y >= top {
			return render.PluginButton{}, false
		}
	} else if l.toast.contains(x-l.mainX, y) || l.activityTip.contains(x-l.mainX, y) || !m.showDashboard(m.cur) {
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
	side := m.inSide(b.X)
	c := m.pluginConnection(side)
	if c == nil {
		return nil
	}
	var cards []view.PluginCard
	features := m.info.Features
	if side {
		s := m.sidebarScope()
		cards, features = m.visibleSidebarCards(s.info.PluginSidebar), s.info.Features
	} else if m.showDashboard(m.cur) && m.dash.data != nil && m.opts.Dashboard.Enabled(config.CardPrefix+b.CardID) && m.registeredWidget("card", b.CardID) {
		cards = m.dash.data.PluginCards
	}
	state := m.pluginState(side, features)
	if !b.Published(cards, state, m.opts.Theme, side) {
		return nil
	}
	if b.Local() {
		state.Activate(b)
		if !side {
			m.dash.built = false
		}
		return nil
	}
	if state.ReadOnly {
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
	q := proto.PluginActParams{CardID: b.CardID, ActionID: b.ActionID, Blocks: true}
	life := m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(life, 5*time.Second)
		defer cancel()
		reply := pluginActionReply{conn: c, rowID: rowID, sidebar: side, binding: r}
		reply.err = c.Call(ctx, proto.MethodPluginsAct, q, &reply.result)
		return reply
	}
}

func (m *Model) finishPluginAction(v pluginActionReply) tea.Cmd {
	delete(m.pluginActions, v.rowID)
	if m.pluginConnection(v.sidebar) != v.conn {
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
		t.editor.ReplaceDraft(render.Clean(v.result.Editor))
	}
	if v.result.Notify != "" {
		return m.notice(v.result.Notify)
	}
	return nil
}
