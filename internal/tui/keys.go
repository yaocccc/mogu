package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
)

// keyHelp is the single list of user-facing actions; /help renders it with
// the effective (possibly remapped) keys from tui.json.
type keyHelp struct {
	scope  text
	action string
	help   text
}

var keymap = []keyHelp{
	{text{"Input", "输入"}, "tui.input.submit", text{"Send; while running, steer (jump the queue)", "发送；运行中为 steer（插队）"}},
	{text{"Input", "输入"}, "app.message.followUp", text{"While running, queue a follow-up (sent after this turn)", "运行中追加 follow-up（本轮结束后发送）"}},
	{text{"Input", "输入"}, "tui.input.newLine", text{"New line", "换行"}},
	{text{"Input", "输入"}, "app.editor.external", text{"Edit the draft in a local editor without sending it", "用本地编辑器修改草稿，不发送"}},
	{text{"Input", "输入"}, "app.interrupt", text{"Abort the run (closes completion or an overlay first)", "中止运行（补全/浮层打开时先关闭它）"}},
	{text{"Input", "输入"}, "app.clear", text{"Clear the input; press twice on an empty input to quit the client", "清空输入；输入为空时连按两次退出客户端"}},
	{text{"Input", "输入"}, "app.clipboard.pasteImage", text{"Paste from the system clipboard: images attach as [imageN] (delete the marker to drop one), copied files become images or @path references, text is inserted", "从系统剪贴板粘贴：图片以 [imageN] 附加（删除标记即移除），复制的文件转为图片或 @路径 引用，文本直接插入"}},
	{text{"Input", "输入"}, "tui.input.copy", text{"With a mouse selection: copy it again (before clearing or quitting)", "有鼠标选区时：再次复制（优先于清空或退出）"}},
	{text{"Input", "输入"}, "app.message.copy", text{"With a mouse selection: copy it again", "有鼠标选区时：再次复制"}},
	{text{"Input", "输入"}, "mogu.session.pending", text{"Review receipts, retrieve input or resume a paused queue", "处理未决回执、取回输入或继续暂停的队列"}},
	{text{"Input", "输入"}, "app.message.dequeue", text{"Move queued messages back into the input", "取回排队消息到输入框"}},
	{text{"Input", "输入"}, "tui.select.up", text{"Recall sent messages when the input is empty", "输入为空时回溯已发送消息"}},
	{text{"Sessions", "会话"}, "app.session.new", text{"New session in the current project (created on first send)", "在当前项目新建会话（首次发送时才创建）"}},
	{text{"Sessions", "会话"}, "app.session.resume", text{"Open the session picker from the input (/resume)", "从输入框打开会话列表（/resume）"}},
	{text{"Sessions", "会话"}, "app.session.previous", text{"Switch to the previous open session", "切换到上一个已打开会话"}},
	{text{"Sessions", "会话"}, "app.session.next", text{"Switch to the next open session", "切换到下一个已打开会话"}},
	{text{"Sessions", "会话"}, "app.exit", text{"Close the current tab (tasks continue in the background); quit when only an empty draft is left", "关闭当前标签（任务在后台继续）；只剩空草稿时退出客户端"}},
	{text{"Sessions", "会话"}, "app.session.fork", text{"Fork from a turn (same as /fork; also hover a message of yours)", "从某一轮分叉（同 /fork；也可悬停自己的消息）"}},
	{text{"Sessions", "会话"}, "mogu.session.rename", text{"Rename the current session or the sidebar selection", "重命名当前会话或侧栏选中项"}},
	{text{"Model", "模型"}, "app.model.select", text{"Open the model panel: ↑↓ move, past the list to Thinking and Fastmode · space apply and stay · ⏎ apply and close · tab or ←→ on the list: backend group (remembered) or enabled/all models · ←→ on Thinking / Fastmode adjust it · alt+←→ / ^←→ Fastmode · esc close", "打开模型面板：↑↓ 移动，越过列表可到思考与 Fastmode · 空格应用不关闭 · ⏎ 应用并关闭 · tab 或列表中 ←→ 切换后端分组（会记住）或启用/全部模型 · 在思考 / Fastmode 行上 ←→ 调整该行 · alt+←→ / ^←→ Fastmode · esc 关闭"}},
	{text{"Model", "模型"}, "app.model.cycleForward", text{"Switch to the next model", "切换到下一个模型"}},
	{text{"Model", "模型"}, "app.model.cycleBackward", text{"Switch to the previous model", "切换到上一个模型"}},
	{text{"Model", "模型"}, "app.thinking.cycle", text{"Cycle the thinking level", "循环思考档位"}},
	{text{"View", "视图"}, "app.thinking.toggle", text{"Show/hide thinking", "显示/隐藏思考内容"}},
	{text{"View", "视图"}, "mogu.settings.open", text{"Open settings", "打开设置"}},
	{text{"View", "视图"}, "mogu.terminal.toggle", text{"Show/hide the terminal (local daemon only)", "显示/隐藏终端（仅限本机 daemon）"}},
	{text{"View", "视图"}, "mogu.tools.toggle", text{"Expand/collapse all tool cards", "展开/折叠全部工具卡片"}},
	{text{"View", "视图"}, "mogu.todos.toggle", text{"Expand/collapse PLAN", "展开/收起 PLAN"}},
	{text{"View", "视图"}, "mogu.todos.up", text{"Scroll PLAN up", "向上滚动 PLAN"}},
	{text{"View", "视图"}, "mogu.todos.down", text{"Scroll PLAN down", "向下滚动 PLAN"}},
	{text{"View", "视图"}, "tui.altScreen.pageUp", text{"Page up", "向上翻页"}},
	{text{"View", "视图"}, "tui.altScreen.pageDown", text{"Page down", "向下翻页"}},
	{text{"View", "视图"}, "tui.altScreen.top", text{"Jump to the top", "跳到开头"}},
	{text{"View", "视图"}, "tui.altScreen.bottom", text{"Jump to the latest and follow", "回到最新并跟随"}},
	{text{"Sidebar", "侧栏"}, "mogu.sidebar.focus", text{"Focus the sidebar (↑↓ select, ⏎ open, esc back)", "聚焦侧栏（↑↓ 选择、⏎ 打开、esc 返回）"}},
	{text{"Sidebar", "侧栏"}, "mogu.sidebar.toggle", text{"Show/hide the sidebar", "显示/隐藏侧栏"}},
	{text{"Sidebar", "侧栏"}, "mogu.session.delete", text{"Delete the selected session while the sidebar has focus (asks first)", "侧栏聚焦时删除选中会话（需确认）"}},
	{text{"Sidebar", "侧栏"}, "app.session.delete", text{"Delete the selected session in the sidebar or resume list (permanently in Archived)", "侧栏/恢复列表中删除选中会话（「已归档」中为永久删除）"}},
	{text{"Sidebar", "侧栏"}, "app.session.rename", text{"Rename the selected session in the resume list (in Archived, ^R restores instead)", "恢复列表中重命名选中会话（「已归档」中 ^R 改为恢复）"}},
}

// A long custom binding moves above its description rather than pushing
// the descriptions of all other shortcuts out of the popup.
const helpLabelLimit = 24

func (m *Model) helpText() string {
	type entry struct{ label, help string }
	var entries []entry
	width := 0
	add := func(label, help string) {
		entries = append(entries, entry{label, help})
		width = max(width, ansi.StringWidth(label))
	}
	scope := ""
	for _, k := range keymap {
		if name := m.say(k.scope); name != scope {
			scope = name
			add("", fmt.Sprintf(m.tr("[%s]", "【%s】"), scope))
		}
		keys := m.opts.Keys.Keys(k.action)
		for i, key := range keys {
			keys[i] = keyName(key)
		}
		if len(keys) == 0 {
			keys = []string{"—"}
		}
		add(strings.Join(keys, " / "), m.say(k.help))
	}
	add("", m.tr("[Slash commands]", "【斜杠命令】"))
	for _, c := range builtins {
		if m.showBuiltin(c) {
			add(strings.TrimSpace("/"+c.name+" "+m.say(c.args)), m.say(c.help))
		}
	}
	var b strings.Builder
	for i, row := range entries {
		if row.label == "" {
			if i > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(row.help)
		} else {
			// Two spaces separate the columns even for a very long custom chord.
			padding := max(0, min(width, helpLabelLimit)-ansi.StringWidth(row.label))
			b.WriteString("  " + row.label + strings.Repeat(" ", padding+2) + row.help)
		}
		b.WriteByte('\n')
	}
	b.WriteString(m.tr("\nRun daemon plugin commands as /<command> (e.g. /todo), even in a draft; use /<id>.<command> (e.g. /todo.todo) for conflicts. Other /commands (extensions, prompt templates, skills) go to Pi unchanged.\n"+
		"@ references files in the current session directory on the daemon host.\n"+
		"Mouse: click the sidebar (project header opens the project list, history, new, session cards, hover for actions), tool cards, overlay options and the footer model; hover history for details; the wheel scrolls; drag over text (conversation, details, input) to copy it, ^C copies it again.\n"+
		"Project list: ↑↓ select · ⏎ switch · → or click ⋯ for Pin/Rename/Delete · the last row adds a project.\n"+
		"Dashboard (empty-session home): hover the heatmap for a day's turns; /setting → Dashboard toggles and orders widgets (⏎/space toggle · [ ] move) and edits the greeting.",
		"\n用 /<命令>（如 /todo）调用 daemon 插件，草稿中也可用；重名时用 /<插件ID>.<命令>（如 /todo.todo）。其余 /命令（扩展、提示词模板、技能）原样发送给 Pi。\n"+
			"@ 引用 daemon 主机上当前会话目录中的文件。\n"+
			"鼠标：点击侧栏（项目头打开项目列表、历史、新建、会话卡片、悬停显示操作按钮）、工具卡片、浮层选项、页脚模型；悬停历史看详情；滚轮滚动；在文字上拖动（对话、详情、输入框）即复制，^C 再次复制。\n"+
			"项目列表：↑↓ 选择 · ⏎ 切换 · → 或点击 ⋯ 打开 置顶/重命名/删除 · 最后一行添加项目。\n"+
			"Dashboard（空会话首页）：悬停热力图查看当天轮数；/setting → Dashboard 开关、排序组件（⏎/space 开关 · [ ] 移动）并编辑欢迎语。"))
	return b.String()
}

// wrapHelp keeps continuation lines under the description. On narrow
// screens stack the columns rather than clipping a binding or command.
func wrapHelp(s string, width int) []string {
	var rows []string
	for row := range strings.SplitSeq(s, "\n") {
		entry, indented := strings.CutPrefix(row, "  ")
		label, text, paired := strings.Cut(entry, "  ")
		if !indented || !paired {
			rows = append(rows, wrapText(row, width)...)
			continue
		}
		text = strings.TrimLeft(text, " ")
		offset := ansi.StringWidth(row) - ansi.StringWidth(text)
		prefix := "  " + label
		if width-offset < 12 || ansi.StringWidth(label) > helpLabelLimit {
			rows = append(rows, wrapText(label, width)...)
			offset = min(2, width/3)
			prefix = ""
		}
		for _, part := range wrapText(text, width-offset) {
			rows = append(rows, fit(prefix, offset)+part)
			prefix = ""
		}
	}
	return rows
}

func (m *Model) key(k tea.KeyPressMsg) tea.Cmd {
	ch := config.KeyChord(k)
	match := m.opts.Keys.Matcher(ch)
	if p := m.top(); p != nil {
		return m.popupKey(p, k)
	}
	if m.form != nil {
		return m.formKey(k, ch)
	}
	if m.picker != nil {
		return m.pickerKey(ch)
	}
	if k.Code == tea.KeyEscape && m.usageValid() {
		shown := m.usageHover.shown
		m.closeUsage()
		if shown {
			return nil
		}
	}
	// The copy keys copy a mouse selection first; other keys end it.
	if cmd, ok := m.selectionKey(match); ok {
		return cmd
	}
	t := m.current()
	// The model panel takes its keys first (pi-goui keys.go); others type.
	if cmd, ok := m.footerKey(t, match, ch, k.Code == tea.KeyEscape); ok {
		return cmd
	}
	// Esc leaves the tool inspector (a nested page first) before any other
	// use (pi-goui keys.go).
	if k.Code == tea.KeyEscape && !m.sideFocus && m.inspectorOpen() {
		m.backInspector()
		return nil
	}
	// Thinking and tool expansion act on an open recording under the pointer.
	if !m.sideFocus && m.inspectorToggle(match) {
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
	case match("mogu.todos.toggle") && m.todosVisible():
		m.toggleTodos()
		return nil
	case match("mogu.todos.up") && m.lay.todoMax > 0 && m.todosVisible():
		m.scrollTodos(-1)
		return nil
	case match("mogu.todos.down") && m.lay.todoMax > 0 && m.todosVisible():
		m.scrollTodos(1)
		return nil
	case match("mogu.sidebar.toggle"):
		m.sideHidden = !m.sideHidden
		return nil
	case match("app.model.select"):
		return m.openFooter(t)
	case match("mogu.settings.open") && !(t.askFocus && t.canAnswer() && t.ask.kind == kindEditor):
		return m.openSettings("")
	case match("mogu.terminal.toggle"):
		return m.toggleTerminal()
	}
	if m.sideFocus {
		return m.sidebarKey(ch)
	}
	// Only the details are visible: never edit or send the hidden draft.
	if m.inspectorBlocksKey(k, ch, match) {
		return nil
	}
	if t.canAnswer() && m.height >= 8 {
		if ch == "f6" {
			if t.askFocus {
				t.askFocus = false
			} else {
				t.focusAsk()
			}
			return nil
		}
		if t.askFocus {
			if ch == "tab" {
				t.askFocus = false
				return nil
			}
			return m.popupKey(t.ask, k)
		}
		if t.editor.Value() == "" && match("tui.input.submit") {
			t.focusAsk()
			return nil
		}
	}
	if cmd, ok := m.completionKey(t, ch); ok {
		return cmd
	}
	switch step := selectionStep(match); {
	case match("app.exit"):
		if len(m.tabs) == 1 && t.unlisted() && t.editor.Value() == "" {
			return m.quit()
		}
		return m.requestClose(t)
	case match("app.clear"):
		if t.editor.Value() != "" || t.pasting > 0 {
			t.editor.SetValue("")
			t.clearImages()
			m.updateCompletion(t)
			return nil
		}
		if time.Since(m.lastClear) < 2*time.Second {
			return m.quit()
		}
		m.lastClear = time.Now()
		return m.notice(fmt.Sprintf(m.tr("Press %s again to quit the client (the daemon and tasks keep running)", "再按一次 %s 退出客户端（daemon 与任务继续运行）"), m.keyLabel("app.clear")))
	case match("mogu.sidebar.focus"):
		m.sideFocus = true
		m.choice = m.activeChoice()
		return nil
	case match("mogu.session.rename"):
		return m.askRename(m.cur.target())
	case match("app.session.resume"):
		return m.openResume(false)
	case match("app.session.fork"):
		return m.openForkPicker()
	case match("app.clipboard.pasteImage"):
		return m.pasteClipboard(t)
	case match("tui.input.submit"):
		return m.send(false)
	case match("app.message.followUp"):
		return m.send(true)
	case match("app.interrupt"):
		if meta := t.meta(); t.ready && (meta.Busy || meta.Compacting) {
			return m.abort()
		}
		return nil
	case match("mogu.session.pending") && m.pendingAction(t) != "":
		return m.runPendingAction(t)
	case match("app.message.dequeue") && t.ready && t.session != "":
		if m.routes && (t.hasQueuedNext() || t.meta().File == "") {
			return m.cancelNext(t)
		}
		return m.call(request{method: proto.MethodSessionDequeue, session: t.session}, proto.SessionRef{Session: t.session})
	case match("app.model.cycleForward"):
		return m.cycleSetting(proto.MethodSessionModels, 1)
	case match("app.model.cycleBackward"):
		return m.cycleSetting(proto.MethodSessionModels, -1)
	case match("app.thinking.cycle"):
		return m.cycleSetting(proto.MethodSessionThinkingLevels, 1)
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
		return m.scrollTranscript(-max(1, m.lay.bodyHeight-1))
	case match("tui.altScreen.pageDown"):
		m.scroll(max(1, m.lay.bodyHeight-1))
		return nil
	case match("tui.altScreen.top"):
		t.follow, t.offset, t.dashOffset = false, 0, 0
		t.noteScroll()
		return m.previousHistory(t)
	case match("tui.altScreen.bottom"):
		t.follow = true
		t.noteScroll()
		t.dashOffset = m.dash.doc.LineCount() // clamped when drawn
		return nil
	case step != 0 && m.atEditorEdge(t, step < 0) && t.recallStep(step):
		return nil
	}
	if match("app.editor.external") {
		return m.editExternal(t)
	}
	return m.editKey(t, k, ch)
}

// A key may be bound to more than one action. Test them in the same order
// in the sidebar, project picker and questionnaire.
func selectionStep(match func(string) bool) int {
	switch {
	case match("tui.select.up"):
		return -1
	case match("tui.select.down"):
		return 1
	}
	return 0
}

func selectionDelta(match func(string) bool, page int) int {
	if step := selectionStep(match); step != 0 {
		return step
	}
	return pageDelta(match, page)
}

func pageDelta(match func(string) bool, page int) int {
	switch {
	case match("tui.select.pageUp"):
		return -max(1, page)
	case match("tui.select.pageDown"):
		return max(1, page)
	}
	return 0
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
	cmd := t.editor.Update(m.opts.Keys.EditorAction(ch, true), k)
	if t.editor.Value() != before {
		t.recall = -1
	}
	return tea.Batch(cmd, m.updateCompletion(t))
}

func (m *Model) paste(content string) tea.Cmd {
	m.sel = mouseSelection{} // copied text never replaces a draft
	content = cleanPasteText(content)
	if m.top() == nil && m.form != nil {
		return m.formPaste(content)
	}
	if m.top() == nil && m.picker != nil {
		return nil
	}
	p := m.top()
	if t := m.cur; p == nil && !m.sideFocus && !m.inspectorFullscreen() && t.canAnswer() && t.askFocus {
		p = t.ask
	}
	if p != nil {
		if p.hasEdit {
			return m.editPopup(p, "", tea.PasteMsg{Content: content})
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
		t.dashOffset = max(0, min(t.dashOffset+delta, m.dash.doc.LineCount()-max(0, m.lay.bodyHeight-t.askHeight)))
		return
	}
	t.noteScroll()
	last := max(0, t.transcriptLines()-m.lay.bodyHeight)
	if t.follow {
		t.offset = last
	}
	limit := last
	if delta < 0 {
		limit += t.historyPadding
	}
	t.offset = max(0, min(limit, t.offset+delta))
	t.follow = t.offset == last
	if !t.follow {
		t.askFocus = false
	}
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
	t.pendingPlugin = nil // a later submission supersedes pending plugin results
	if cmd, ok := m.slash(text); ok {
		// A recovery command can populate the editor with its own images.
		if t.editor.Value() == "" {
			t.clearImages()
		}
		return cmd
	}
	meta := t.meta()
	switch {
	case m.workspace != nil && t.unlisted():
		// A final unsubscribe may still be pending on the other host.
		return m.warn(m.tr("Choose New session in the workspace to send · draft kept", "请从工作区新建会话后发送 · 草稿已保留"))
	case m.conn == nil:
		return m.warn(m.tr("Not connected to the daemon · draft kept", "未连接 daemon · 草稿已保留"))
	case !m.nativeHandoff() && t.localRoute != "" || !m.routes && (t.draftRoute != "" || t.creationID != "" || len(t.operations) > 0 || len(t.unsent) > 0):
		return m.warn(m.tr("Routes unavailable · reselect the model or start a new draft; input kept", "路由不可用 · 请重新选择模型或新建草稿；输入已保留"))
	case t.pasting > 0:
		return m.warn(m.tr("Reading the clipboard, send again in a moment", "正在读取剪贴板，请稍后再发送"))
	case m.negotiating || t.sending || t.creating:
		return m.warn(m.tr("The previous message is still being sent", "上一条消息仍在发送中"))
	case t.session == "" && (t.opening || t.file != "" || t.logicalID != ""):
		return m.warn(m.tr("Opening the session, please wait", "正在打开会话，请稍候"))
	case t.session != "" && !t.ready:
		return m.warn(m.tr("Syncing the session, please wait", "正在同步会话，请稍候"))
	case meta.ReadOnly && m.canSelectUnbound(t) && meta.SelectedRoute == "":
		return m.warn(m.tr("Select a route in /model before the first send · draft kept", "首发前请先在 /model 选择路由 · 草稿已保留"))
	case meta.ReadOnly && !m.canSelectUnbound(t):
		if meta.Owner == "" {
			return m.warn(m.tr("Read-only; cannot send · draft kept", "只读，不能发送 · 草稿已保留"))
		}
		return m.warn(fmt.Sprintf(m.tr("Read-only (%s); cannot send", "只读（%s），不能发送"), line(meta.Owner)))
	}
	// Only images the text still refers to are sent, renumbered from 1.
	draft, images := referencedImages(draft, t.images)
	text = strings.TrimSpace(draft)
	behavior := ""
	if follow {
		behavior = proto.BehaviorFollowUp
	} else if meta.Busy {
		behavior = proto.BehaviorSteer
	}
	params := proto.PromptParams{Session: t.session, Text: text, Behavior: behavior, Images: images}
	if promptTooLarge(params) {
		return m.warn(fmt.Sprintf(m.tr("The message with its images exceeds the %d MiB limit · draft kept; remove some [imageN]", "消息连同图片超过 %d MiB 上限 · 草稿已保留，请删除部分 [imageN]"), promptFrameLimit>>20))
	}
	if m.routes && !m.checkRouteSend(t, images) {
		return nil
	}
	intent := ""
	bind := meta.SelectedRoute == ""
	if m.routes && t.session != "" && !bind {
		_, level := m.selectedRoute(t)
		if level != meta.SelectedThinking {
			// The directory invalidated the selection. A different level cannot
			// steer the active turn; older daemons need an explicit re-selection.
			intent, bind = "next", !m.nativeHandoff()
		} else {
			intent = routedIntent(t, follow)
		}
		if intent == "" {
			return m.warn(m.tr("Requested input intent unavailable · draft kept", "当前不支持此输入意图 · 草稿已保留"))
		}
	}
	t.sending = true
	t.echo = &echo{text: text, draft: draft, from: t.snapshot.ItemBase + len(t.snapshot.Items), images: images}
	t.editor.SetValue("")
	t.images = nil
	t.comp = completion{}
	t.recall = -1
	t.follow = true
	t.dirty = true
	if t.session == "" {
		return m.create(t, draft)
	}
	if m.routes {
		if bind {
			r, level := m.selectedRoute(t)
			v := meta.SelectionVersion
			if m.nativeHandoff() {
				return m.seq(m.submitStep(t, r.RouteID, v, "next", text, draft, images))
			}
			return m.call(request{method: proto.MethodSessionSelectRoute, tab: t.id, session: t.session, action: "bind-first", model: r.RouteID, draft: draft, input: &params}, proto.SelectRouteParams{Session: t.session, RouteID: r.RouteID, Thinking: level, ExpectedSelectionVersion: &v})
		}
		if intent == "next" && meta.Busy {
			m.notice(m.tr("Submitting for the next turn · frozen route: ", "正在提交下轮输入 · 冻结路由：") + m.routeLabel(t, meta.SelectedRoute))
		}
		return m.seq(m.submitStep(t, meta.SelectedRoute, meta.SelectionVersion, intent, text, draft, images))
	}
	prompt := step{request{method: proto.MethodSessionPrompt, session: t.session, tab: t.id, draft: draft}, params}
	steps := m.stagedSteps(t)
	for i := range steps {
		steps[i].r.draft = draft
	}
	return m.seq(append(steps, prompt)...)
}
