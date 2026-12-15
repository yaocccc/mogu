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

type pluginActionReply struct {
	conn    *client.Client
	rowID   string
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

// Both controls share the row's pending state. The last drawn layout may
// briefly outlive the snapshot, so resolve the target again before sending.
func pluginActionRow(cards []view.PluginCard, b render.PluginButton) string {
	for _, card := range cards {
		if card.ID != b.CardID {
			continue
		}
		for _, a := range render.InteractiveRows(card, true) {
			if a.ID == b.ActionID && (a.Checked == nil || !*a.Checked || a.CanUncheck) {
				return a.ID
			}
			if a.Checked != nil && a.DeleteActionID != "" && a.DeleteActionID == b.ActionID {
				return a.ID
			}
		}
	}
	return ""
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
	rowID := pluginActionRow(cards, b)
	if rowID == "" || m.pluginActions[rowID] || !slices.Contains(features, proto.FeaturePluginActions) {
		return nil
	}
	if m.pluginActions == nil {
		m.pluginActions = map[string]bool{}
	}
	m.pluginActions[rowID] = true
	t := m.cur
	r := request{tab: t.id, session: t.session, cwd: t.cwd, logicalID: t.logicalID, epoch: t.epoch, version: t.editor.Revision()}
	q := proto.PluginActParams{CardID: b.CardID, ActionID: b.ActionID}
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
