package tui

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

const contextHost = "header.ctx_stat"

func (m *Model) focusedPluginPane() *popup {
	if p := m.inspector.plugin; p != nil && !m.sideFocus && (p.panel.focused || m.inspectorFullscreen()) {
		return p
	}
	return nil
}

func contextBinding(info proto.DaemonInfo) proto.PluginBinding {
	b := info.PluginBindings[contextHost]
	if !slices.Contains(info.Features, proto.FeaturePlugins) || !slices.Contains(info.Features, proto.FeaturePluginBlocks) ||
		!pluginCommandName.MatchString(b.Command) || !slices.Contains(info.PluginCommands, b.Command) || strings.TrimSpace(b.ID) == "" {
		return proto.PluginBinding{}
	}
	return b
}

// Host activation is not a slash command. The loading popup owns the reply;
// neither the draft nor pending command recovery participates in this call.
func (m *Model) activateContext(t *tab) tea.Cmd {
	if !m.canOpenPluginView(t) {
		return nil
	}
	m.pluginSeq++
	b := contextBinding(m.info)
	if m.conn == nil || b.ID == "" || !t.ready || t.session == "" {
		m.showContextUsage(t, false)
		return nil
	}
	p := newPopup(kindText, m.tr("Context usage", "上下文用量"))
	p.tag, p.session, p.version, p.message = contextHost, t.session, m.pluginSeq, m.tr("Loading…", "加载中…")
	r := request{method: proto.MethodPluginsRun, action: contextHost, pluginSeq: m.pluginSeq, version: m.generation,
		tab: t.id, session: t.session, epoch: t.epoch, logicalID: t.logicalID}
	p.stash = r
	m.push(p)
	return m.call(r, proto.PluginRunParams{Name: b.Command, Binding: b.ID, Blocks: true, Session: r.session, BindingEpoch: &r.epoch})
}

// A lost binding and a failed reply may only replace their own loading
// popup, on the same connection and session that initiated the request.
func (m *Model) contextCurrent(r request, t *tab) bool {
	return m.conn != nil && m.generation == r.version && m.pluginSeq == r.pluginSeq &&
		t != nil && t == m.cur && t.ready && t.id == r.tab && t.session == r.session &&
		t.epoch == r.epoch && t.logicalID == r.logicalID && m.canOpenPluginView(t)
}

func (m *Model) contextReply(r request, t *tab, msg client.Message) tea.Cmd {
	p := m.findPopup(contextHost)
	if p == nil || p.version != r.pluginSeq {
		return nil
	}
	active := m.top() == p
	m.pop(p)
	if !active || !m.contextCurrent(r, t) {
		return nil
	}
	var result proto.PluginRunResult
	if msg.Error == nil && json.Unmarshal(msg.Result, &result) == nil && m.openPluginView(t, result.Open, true) {
		return nil
	}
	m.showContextUsage(t, true)
	return nil
}

func (m *Model) showContextUsage(t *tab, failed bool) {
	meta := t.meta()
	st := meta.Stats
	var blocks []view.DisplayBlock
	if failed {
		blocks = append(blocks, view.DisplayBlock{Kind: "text", Text: m.tr("Plugin unavailable · not retried", "插件不可用 · 未重试")})
	}
	add := func(label string, n int) {
		blocks = append(blocks, view.DisplayBlock{Kind: "field", Label: label, Text: fmt.Sprint(n)})
	}
	if st.ContextTokens != nil && *st.ContextTokens >= 0 {
		add(m.tr("Tokens", "已用 Token"), *st.ContextTokens)
	}
	window := st.ContextWindow
	if window <= 0 {
		window = meta.Model.ContextWindow
	}
	if window > 0 {
		add(m.tr("Window", "上下文窗口"), window)
	}
	if st.Input > 0 || st.Output > 0 {
		add(m.tr("Input", "输入"), st.Input)
		add(m.tr("Output", "输出"), st.Output)
	}
	label := render.ContextLabel(meta)
	if label == "" {
		label = m.tr("Unavailable", "暂无数据")
	}
	blocks = append(blocks, view.DisplayBlock{Kind: "text", Text: label})
	m.openPluginView(t, &view.PluginView{Container: "modal", Title: m.tr("Context usage", "上下文用量"), Blocks: blocks}, false)
}

func (m *Model) dismissBoundView() {
	loading := m.top()
	m.dropModals(func(p *popup) bool { return p.tag == contextHost })
	if p := m.inspector.plugin; p != nil && p.tag == contextHost {
		m.closeInspector()
	}
	if loading != nil && loading.tag == contextHost {
		if r, ok := loading.stash.(request); ok && m.contextCurrent(r, m.cur) {
			m.showContextUsage(m.cur, true)
		}
	}
}

// Older pluginPanelsV1 results are transcripts, never a second UI protocol.
func legacyPanelText(doc *proto.PluginPanel) *view.PluginView {
	var lines []string
	appendBlocks := func(blocks []proto.PluginPanelBlock) {
		for _, b := range blocks {
			text := b.Text
			if b.Kind == "meter" {
				text += fmt.Sprintf(" %.0f%%", 100*b.Value)
			}
			if text != "" {
				lines = append(lines, text)
			}
			for _, row := range b.Rows {
				lines = append(lines, strings.Join(row, " | "))
			}
		}
	}
	for _, tab := range doc.Tabs {
		lines = append(lines, tab.Title)
		appendBlocks(tab.Blocks)
		for _, item := range tab.Items {
			lines = append(lines, strings.TrimSpace(item.Title+" "+item.Value))
			appendBlocks(item.Detail)
		}
	}
	return &view.PluginView{Container: "modal", Title: doc.Title, Blocks: []view.DisplayBlock{{Kind: "text", Text: strings.Join(lines, "\n")}}}
}
