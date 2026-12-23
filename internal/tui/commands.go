package tui

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

// command is a client-side slash command. Except for the reserved plugin
// prefix, unknown commands go to the backend unchanged.
type command struct {
	name       string
	args, help text
	run        func(m *Model, arg string) tea.Cmd
}

// text is a piece of Mogu's own UI copy in both languages; it is picked when
// shown, so a language switch applies to lists built earlier.
type text struct{ en, zh string }

func (s text) in(l i18n.Language) string { return l.Text(s.en, s.zh) }

// say shows s in the current UI language.
func (m *Model) say(s text) string { return s.in(m.opts.Theme.Language) }

// builtins is filled in init to break the initialization cycle with /help.
var builtins []command

func init() {
	builtins = []command{
		{"home", text{}, text{"Show Home", "返回首页"}, func(m *Model, _ string) tea.Cmd { return m.goHome() }},
		{"new", text{}, text{"New session (a local draft; the session file is created on first send)", "新建会话（本地草稿，首次发送时才创建会话文件）"}, func(m *Model, _ string) tea.Cmd { return m.newDraft() }},
		{"project", text{}, text{"Choose, add or manage projects in the sidebar", "在侧栏选择、添加或管理项目"}, func(m *Model, _ string) tea.Cmd { return m.openProjectPicker() }},
		{"resume", text{}, text{"Browse and resume past sessions", "浏览并恢复历史会话"}, func(m *Model, _ string) tea.Cmd { return m.openResume(false) }},
		{"model", text{}, text{"Open the model panel (model, thinking level, Fastmode)", "打开模型面板（模型、思考档位、Fastmode）"}, func(m *Model, _ string) tea.Cmd { return m.openFooter(m.cur) }},
		{"worktree", text{}, text{"Choose or create a Git worktree for this draft", "为当前草稿选择或创建 Git 工作树"}, (*Model).openDraftTree},
		{"name", text{"[name]", "[名称]"}, text{"Rename the current session", "重命名当前会话"}, func(m *Model, arg string) tea.Cmd {
			if arg == "" {
				return m.askRename(m.cur.target())
			}
			return m.rename(m.cur.target(), arg)
		}},
		{"fork", text{}, text{"Fork from a turn into a new session (opens in a new tab)", "从某一轮分叉出新会话（在新标签打开）"}, func(m *Model, _ string) tea.Cmd { return m.openForkPicker() }},
		{"handoff", text{}, text{"Prepare a handoff draft for another backend (opens a new draft tab)", "为其他后端准备交接草稿（在新草稿标签打开）"}, func(m *Model, _ string) tea.Cmd { return m.openHandoffPicker() }},
		{"archive", text{}, text{"Archive the current session (asks first)", "归档当前会话（需确认）"}, func(m *Model, _ string) tea.Cmd { return m.askArchive(m.cur.target()) }},
		{"delete", text{}, text{"Delete the current session permanently (asks first)", "永久删除当前会话（需确认）"}, func(m *Model, _ string) tea.Cmd { return m.askDelete(m.cur.target()) }},
		{"close", text{}, text{"Close the current tab (a running task continues in the daemon)", "关闭当前标签（运行中的任务在 daemon 后台继续）"}, func(m *Model, _ string) tea.Cmd { return m.requestClose(m.cur) }},
		{"compact", text{"[instructions]", "[说明]"}, text{"Compact the context", "压缩上下文"}, func(m *Model, arg string) tea.Cmd {
			t := m.cur
			r := request{method: proto.MethodSessionCompact, session: t.session, tab: t.id, version: t.owner.compact}
			if arg != "" {
				r.action, r.version = "instructions", t.owner.customCompact
			}
			return m.call(r, proto.CompactParams{Session: t.session, Target: t.actionTarget(), Instructions: arg})
		}},
		{"abort", text{}, text{"Abort the current run", "中止当前运行"}, func(m *Model, _ string) tea.Cmd { return m.abort() }},
		{"reload", text{}, text{"Reload mogud plugins and config for every client (listen and backends need a restart)", "为所有客户端重载 mogud 插件与配置（监听地址和后端需重启）"}, (*Model).reload},
		{"terminal", text{}, text{"Show/hide the terminal (local daemon only)", "显示/隐藏终端（仅限本机 daemon）"}, func(m *Model, arg string) tea.Cmd {
			if arg != "" {
				return m.warn(m.tr("/terminal takes no arguments", "/terminal 不接受参数"))
			}
			return m.toggleTerminal()
		}},
		{"setting", text{"[group]", "[分组]"}, text{"Settings: appearance, Dashboard, quota, terminal, plugins, connection and backend-tools", "设置：外观、首页、额度、终端、插件、连接与后端工具"}, (*Model).openSettings},
		{"help", text{}, text{"Key bindings and commands", "快捷键与命令速查"}, func(m *Model, _ string) tea.Cmd { return m.openHelp() }},
		{"quit", text{}, text{"Quit the client (the daemon and tasks keep running)", "退出客户端（daemon 与任务继续运行）"}, func(m *Model, _ string) tea.Cmd { return m.quit() }},
	}
}

var summaryCommand = command{"summary", text{}, text{"Show the current session summary", "查看当前会话摘要"}, func(m *Model, _ string) tea.Cmd { return m.openSummary() }}

// listing applies the same grants to Help and slash completion.
func (c command) listing(a proto.SessionActions) (command, bool) {
	if c.name == "fork" && !a.Fork || c.name == "handoff" && !a.Handoff || c.name == "compact" && !a.Compact {
		return c, false
	}
	if c.name == "compact" && !a.CompactInstructions {
		c.args = text{}
	}
	return c, true
}

func (m *Model) builtinCommands() []command {
	if m.hasSummary() {
		return append(slices.Clip(builtins), summaryCommand)
	}
	return builtins
}

func (m *Model) findBuiltin(name string) (command, bool) {
	if name == summaryCommand.name && m.hasSummary() {
		return summaryCommand, true
	}
	return findBuiltin(name)
}

func findBuiltin(name string) (command, bool) {
	for _, c := range builtins {
		if c.name == name {
			return c, true
		}
	}
	return command{}, false
}

func (t *tab) hasNativeCommand(name string) bool {
	return slices.ContainsFunc(t.offlineCommands(), func(c proto.Command) bool { return c.Name == name })
}

// slash runs a client or daemon command; ok is false for text that goes to the backend.
func (m *Model) slash(text string, follow bool) (tea.Cmd, bool) {
	if !strings.HasPrefix(text, "/") {
		return nil, false
	}
	text = strings.TrimPrefix(text, "/")
	if cmd, ok := m.pluginSlash(text); ok {
		return cmd, true
	}
	name, arg, _ := strings.Cut(text, " ")
	// Reserved actions must never fall through to an ordinary input,
	// including pasted instructions separated by a tab or newline.
	token := name
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		token = text[:i]
		if token == "compact" || token == "fork" || token == "handoff" || token == "worktree" {
			name, arg = token, text[i:]
		}
	}
	c, ok := m.findBuiltin(name)
	if !ok {
		switch {
		case m.cur.hasNativeCommand(token):
			// A catalog belongs to the owner, not a staged handoff route.
			s := m.cur.meta()
			r, known := routeByID(m.routeRows(m.cur), s.SelectedRoute)
			if known && r.BackendID != s.Source || !known && s.SelectedRoute != s.ActiveRoute {
				return m.warn(m.tr("Command unavailable · draft kept", "命令不可用 · 草稿已保留")), true
			}
			return nil, false
		case token != "" && m.cur.owner.retiredCommands[token]:
			return m.wakeCommand(m.cur, token, follow), true
		case name == summaryCommand.name:
			c = summaryCommand
		default:
			return nil, false
		}
	}
	arg = strings.TrimSpace(arg)
	a := m.cur.actions()
	switch {
	case name == "worktree":
		return c.run(m, arg), true // validate before consuming the command
	case name == "compact" && (!a.Compact || arg != "" && !a.CompactInstructions):
		return m.warn(m.tr("Compaction unavailable with these options · draft kept", "当前不支持此压缩操作 · 草稿已保留")), true
	case name == "fork" && !a.Fork:
		return m.openForkPicker(), true // explain the refusal without clearing the editor
	case name == "handoff" && !a.Handoff:
		return m.openHandoffPicker(), true // explain the refusal without clearing the editor
	}
	// The command text is not a draft: clear it first, so a command that
	// looks at the input (/close asks before discarding one) sees it empty.
	m.cur.pendingPlugin = nil
	m.cur.setDraft("")
	return c.run(m, arg), true
}

func (m *Model) abort() tea.Cmd {
	if !m.requireSession() {
		return nil
	}
	p := proto.SessionRef{Session: m.sid()}
	p.BindingEpoch = m.cur.stopEpoch()
	p.Operation = m.cur.runningOperation()
	return m.call(request{method: proto.MethodSessionAbort, session: p.Session}, p)
}

// sidebarCommand saves the position chosen in Settings.
func (m *Model) sidebarCommand(position string) tea.Cmd {
	m.opts.SidebarRight = position == "right"
	m.side.tooltip = nil
	if err := config.SaveSidebarPosition(position); err != nil {
		m.fail(fmt.Sprintf(m.tr("Sidebar moved %s, but saving failed: ", "侧栏已移到 %s，但保存失败："), position) + err.Error())
	} else {
		m.notice(m.tr("Sidebar position saved: ", "侧栏位置已保存：") + position)
	}
	return nil
}
