package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// keyHelp is the single list of user-facing actions; /help renders it with
// the effective (possibly remapped) keys from tui.json.
type keyHelp struct{ scope, action, help string }

var keymap = []keyHelp{
	{"输入", "tui.input.submit", "发送；运行中为 steer（插队）"},
	{"输入", "app.message.followUp", "运行中追加 follow-up（本轮结束后发送）"},
	{"输入", "tui.input.newLine", "换行"},
	{"输入", "app.interrupt", "中止运行（补全/浮层打开时先关闭它）"},
	{"输入", "app.clear", "清空输入；输入为空时连按两次退出客户端"},
	{"输入", "app.message.dequeue", "取回排队消息到输入框"},
	{"输入", "tui.select.up", "输入为空时回溯已发送消息"},
	{"会话", "app.session.new", "在当前项目新建会话（首次发送时才创建）"},
	{"会话", "app.session.previous", "切换到上一个已打开会话"},
	{"会话", "app.session.next", "切换到下一个已打开会话"},
	{"会话", "app.exit", "关闭当前标签（任务在后台继续）；只剩空草稿时退出客户端"},
	{"会话", "mogu.session.rename", "重命名当前会话或侧栏选中项"},
	{"模型", "app.model.select", "打开模型面板：↑↓ 选择 · Enter 应用 · Tab 启用/全部模型 · ←→ 思考档位 · Alt/Ctrl+←→ Fastmode · Esc 关闭"},
	{"模型", "app.model.cycleForward", "切换到下一个模型"},
	{"模型", "app.model.cycleBackward", "切换到上一个模型"},
	{"模型", "app.thinking.cycle", "循环思考档位"},
	{"视图", "app.thinking.toggle", "显示/隐藏思考内容"},
	{"视图", "mogu.tools.toggle", "展开/折叠全部工具卡片"},
	{"视图", "tui.altScreen.pageUp", "向上翻页"},
	{"视图", "tui.altScreen.pageDown", "向下翻页"},
	{"视图", "tui.altScreen.top", "跳到开头"},
	{"视图", "tui.altScreen.bottom", "回到最新并跟随"},
	{"侧栏", "mogu.sidebar.focus", "聚焦侧栏（↑↓ 选择、Enter 打开、Esc 返回）"},
	{"侧栏", "mogu.sidebar.toggle", "显示/隐藏侧栏"},
	{"侧栏", "mogu.session.delete", "侧栏聚焦时删除选中会话（需确认）"},
	{"侧栏", "app.session.delete", "侧栏/恢复列表中删除选中会话"},
	{"侧栏", "app.session.rename", "侧栏/恢复列表中重命名选中会话"},
}

// keyLabel shows the first effective key of an action.
func (m *Model) keyLabel(action string) string {
	keys := m.opts.Keys.Keys(action)
	if len(keys) == 0 {
		return "—"
	}
	return keys[0]
}

func (m *Model) helpText() string {
	var b strings.Builder
	scope := ""
	for _, k := range keymap {
		if k.scope != scope {
			if scope != "" {
				b.WriteString("\n")
			}
			scope = k.scope
			fmt.Fprintf(&b, "【%s】\n", scope)
		}
		fmt.Fprintf(&b, "  %-16s %s\n", strings.Join(m.opts.Keys.Keys(k.action), " / "), k.help)
	}
	b.WriteString("\n【斜杠命令】\n")
	for _, c := range builtins {
		fmt.Fprintf(&b, "  /%-16s %s\n", strings.TrimSpace(c.name+" "+c.args), c.help)
	}
	b.WriteString("\n其余 /命令（扩展、提示词模板、技能）原样发送给 Pi；草稿与未运行的会话只补全内置命令。\n@ 引用 daemon 主机上当前会话目录中的文件。\n鼠标：点击侧栏（项目头打开项目列表、历史、新建、会话卡片、悬停“关闭/删除”）、工具卡片、浮层选项、页脚模型；悬停历史与计划步骤看详情；滚轮滚动。\n项目列表：↑↓ 选择 · Enter 切换 · → 或点击 ⋯ 打开 置顶/重命名/删除 · 最后一行添加项目。\nDashboard（空会话首页）：悬停热力图查看当天轮数；/dashboard 开关、排序组件（Enter/Space 开关 · [ ] 移动）并编辑欢迎语。")
	return b.String()
}

func (m *Model) key(k tea.KeyPressMsg) tea.Cmd {
	ch := config.KeyChord(k)
	match := func(a string) bool { return m.opts.Keys.Match(a, ch) }
	if p := m.top(); p != nil {
		// Switching sessions leaves a pending extension dialog unanswered; it
		// pops up again when its session is focused.
		if p.dialog != "" && (match("app.session.previous") || match("app.session.next")) {
			return m.cycle(map[bool]int{true: -1, false: 1}[match("app.session.previous")])
		}
		return m.popupKey(p, k)
	}
	if m.form != nil {
		return m.formKey(k, ch)
	}
	if m.picker != nil {
		return m.pickerKey(ch)
	}
	t := m.current()
	// The model panel takes its keys first (pi-goui keys.go); others type.
	if cmd, ok := m.footerKey(t, match, k.Code == tea.KeyEscape); ok {
		return cmd
	}
	// Esc closes the tool inspector before any other use (pi-goui keys.go).
	if k.Code == tea.KeyEscape && !m.sideFocus && m.inspectorOpen() {
		m.closeInspector()
		return nil
	}
	// Global keys work from the sidebar and the editor.
	switch {
	case match("app.session.new"):
		return m.newDraft()
	case match("app.session.previous"):
		return m.cycle(-1)
	case match("app.session.next"):
		return m.cycle(1)
	case match("mogu.sidebar.toggle"):
		m.sideHidden = !m.sideHidden
		return nil
	case match("app.model.select"):
		return m.openFooter(t)
	}
	if m.sideFocus {
		return m.sidebarKey(ch)
	}
	// Only the details are visible: never edit or send the hidden draft.
	if m.inspectorBlocksKey(k, match) {
		return nil
	}
	if cmd, ok := m.completionKey(t, ch); ok {
		return cmd
	}
	switch {
	case match("app.exit"):
		if len(m.tabs) == 1 && t.unlisted() && t.editor.Value() == "" {
			return m.quit()
		}
		return m.requestClose(t)
	case match("app.clear"):
		if t.editor.Value() != "" {
			t.editor.SetValue("")
			m.updateCompletion(t)
			return nil
		}
		if time.Since(m.lastClear) < 2*time.Second {
			return m.quit()
		}
		m.lastClear = time.Now()
		m.notice("再按一次 " + m.keyLabel("app.clear") + " 退出客户端（daemon 与任务继续运行）")
		return nil
	case match("mogu.sidebar.focus"):
		m.sideFocus = true
		m.choice = m.activeChoice()
		return nil
	case match("mogu.session.rename"):
		return m.askRename(m.currentTarget())
	case match("tui.input.submit"):
		return m.send(false)
	case match("app.message.followUp"):
		return m.send(true)
	case match("app.interrupt"):
		if meta := t.meta(); t.ready && (meta.Busy || meta.Compacting) {
			return m.abort()
		}
		return nil
	case match("app.message.dequeue") && t.ready && t.session != "":
		return m.call(request{method: proto.MethodSessionDequeue, session: t.session}, proto.SessionRef{Session: t.session})
	case match("app.model.cycleForward"):
		return m.requestModels(1)
	case match("app.model.cycleBackward"):
		return m.requestModels(-1)
	case match("app.thinking.cycle"):
		return m.requestThinking()
	case match("app.thinking.toggle"):
		t.thinking = !t.thinking
		t.dirty = true
		return nil
	case match("mogu.tools.toggle"):
		t.expanded = !t.expanded
		t.folds = map[string]bool{}
		t.dirty = true
		return nil
	case match("tui.altScreen.pageUp"):
		m.scroll(-max(1, m.lay.bodyHeight-1))
		return nil
	case match("tui.altScreen.pageDown"):
		m.scroll(max(1, m.lay.bodyHeight-1))
		return nil
	case match("tui.altScreen.top"):
		t.follow, t.offset, t.dashOffset = false, 0, 0
		return nil
	case match("tui.altScreen.bottom"):
		t.follow = true
		t.dashOffset = m.dash.doc.LineCount() // clamped when drawn
		return nil
	case (match("tui.select.up") || match("tui.select.down")) && m.atEditorEdge(t, match("tui.select.up")):
		d := 1
		if match("tui.select.up") {
			d = -1
		}
		if t.recallStep(d) {
			return nil
		}
	}
	return m.editKey(t, k, ch)
}

// atEditorEdge allows history recall only when the caret cannot move further.
func (m *Model) atEditorEdge(t *tab, up bool) bool {
	if t.recall >= 0 || t.editor.Value() == "" {
		return true
	}
	if up {
		return t.editor.Area.Line() == 0
	}
	return t.editor.Area.Line() >= t.editor.Area.LineCount()-1
}

func (m *Model) editKey(t *tab, k tea.KeyPressMsg, ch string) tea.Cmd {
	before := t.editor.Value()
	var cmd tea.Cmd
	handled := false
	for _, a := range m.opts.Keys.Actions() {
		if (strings.HasPrefix(a, "tui.editor.") || a == "tui.input.newLine") && m.opts.Keys.Match(a, ch) {
			cmd, handled = t.editor.Update(a, k), true
			break
		}
	}
	if !handled {
		cmd = t.editor.Update("", k)
	}
	if t.editor.Value() != before {
		t.recall = -1
	}
	return tea.Batch(cmd, m.updateCompletion(t))
}

func (m *Model) paste(content string) tea.Cmd {
	content = render.Clean(content)
	if m.top() == nil && m.form != nil {
		return m.formPaste(content)
	}
	if m.top() == nil && m.picker != nil {
		return nil
	}
	if p := m.top(); p != nil {
		if p.hasEdit {
			before := p.edit.Value()
			cmd := p.edit.Update("", tea.PasteMsg{Content: content})
			if p.edit.Value() != before {
				return tea.Batch(cmd, m.popupChanged(p))
			}
			return cmd
		}
		return nil
	}
	if m.sideFocus || m.inspectorFullscreen() {
		return nil
	}
	t := m.current()
	cmd := t.editor.Update("", tea.PasteMsg{Content: content})
	return tea.Batch(cmd, m.updateCompletion(t))
}

func (m *Model) scroll(delta int) {
	t := m.current()
	if m.showDashboard(t) {
		// The dashboard scrolls on its own; clamped when drawn.
		t.dashOffset = max(0, min(t.dashOffset+delta, m.dash.doc.LineCount()-m.lay.bodyHeight))
		return
	}
	last := max(0, t.doc.LineCount()-m.lay.bodyHeight)
	if t.follow {
		t.offset = last
	}
	t.offset = max(0, min(last, t.offset+delta))
	t.follow = t.offset == last
}

// send submits the draft. The editor clears at once and a local echo shows
// the message until the daemon confirms; on failure the draft returns. A
// draft tab is created on its first send (session.new, subscribe, prompt);
// settings staged on an offline tab are applied before the prompt.
func (m *Model) send(follow bool) tea.Cmd {
	t := m.cur
	draft := t.editor.Value()
	text := strings.TrimSpace(draft)
	if text == "" {
		return nil
	}
	if cmd, ok := m.slash(text); ok {
		t.editor.SetValue("")
		t.comp = completion{}
		return cmd
	}
	meta := t.meta()
	switch {
	case m.conn == nil:
		m.warn("未连接 daemon · 草稿已保留")
		return nil
	case t.sending || t.creating:
		m.warn("上一条消息仍在发送中")
		return nil
	case t.session == "" && (t.opening || t.file != ""):
		m.warn("正在打开会话，请稍候")
		return nil
	case t.session != "" && !t.ready:
		m.warn("正在同步会话，请稍候")
		return nil
	case meta.ReadOnly:
		m.warn("只读：会话正被 " + line(meta.Owner) + " 写入，不能发送")
		return nil
	}
	t.sending = true
	t.echo = &echo{text: text, draft: draft, base: t.userCount(text)}
	t.editor.SetValue("")
	t.comp = completion{}
	t.recall = -1
	t.follow = true
	t.dirty = true
	if t.session == "" {
		return m.create(t, draft)
	}
	behavior := ""
	if follow {
		behavior = proto.BehaviorFollowUp
	} else if meta.Busy {
		behavior = proto.BehaviorSteer
	}
	prompt := step{request{method: proto.MethodSessionPrompt, session: t.session, tab: t.id, draft: draft}, proto.PromptParams{Session: t.session, Text: text, Behavior: behavior}}
	steps := m.stagedSteps(t)
	if len(steps) == 0 {
		return m.call(prompt.r, prompt.p)
	}
	for i := range steps {
		steps[i].r.draft = draft
	}
	return m.seq(append(steps, prompt)...)
}
