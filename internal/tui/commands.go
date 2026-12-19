package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

// command is a client-side slash command. Except for the reserved plugin
// prefix, unknown commands go to Pi unchanged.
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
		{"new", text{}, text{"New session (a local draft; the session file is created on first send)", "新建会话（本地草稿，首次发送时才创建会话文件）"}, func(m *Model, _ string) tea.Cmd { return m.newDraft() }},
		{"project", text{}, text{"Choose, add or manage projects in the sidebar", "在侧栏选择、添加或管理项目"}, func(m *Model, _ string) tea.Cmd { return m.openProjectPicker() }},
		{"resume", text{}, text{"Browse and resume past sessions", "浏览并恢复历史会话"}, func(m *Model, _ string) tea.Cmd { return m.openResume(false) }},
		{"model", text{}, text{"Open the model panel (model, thinking level, Fastmode)", "打开模型面板（模型、思考档位、Fastmode）"}, func(m *Model, _ string) tea.Cmd { return m.openFooter(m.cur) }},
		{"name", text{"[name]", "[名称]"}, text{"Rename the current session", "重命名当前会话"}, func(m *Model, arg string) tea.Cmd {
			if arg == "" {
				return m.askRename(m.cur.target())
			}
			return m.rename(m.cur.target(), arg)
		}},
		{"fork", text{}, text{"Fork from a turn into a new session (opens in a new tab)", "从某一轮分叉出新会话（在新标签打开）"}, func(m *Model, _ string) tea.Cmd { return m.openForkPicker() }},
		{"archive", text{}, text{"Archive the current session (asks first)", "归档当前会话（需确认）"}, func(m *Model, _ string) tea.Cmd { return m.askArchive(m.cur.target()) }},
		{"delete", text{}, text{"Delete the current session permanently (asks first)", "永久删除当前会话（需确认）"}, func(m *Model, _ string) tea.Cmd { return m.askDelete(m.cur.target()) }},
		{"close", text{}, text{"Close the current tab (a running task continues in the daemon)", "关闭当前标签（运行中的任务在 daemon 后台继续）"}, func(m *Model, _ string) tea.Cmd { return m.requestClose(m.cur) }},
		{"compact", text{"[instructions]", "[说明]"}, text{"Compact the context", "压缩上下文"}, func(m *Model, arg string) tea.Cmd {
			if !m.requireSession() {
				return nil
			}
			return m.call(request{method: proto.MethodSessionCompact, session: m.sid()}, proto.CompactParams{Session: m.sid(), Instructions: arg})
		}},
		{"abort", text{}, text{"Abort the current run", "中止当前运行"}, func(m *Model, _ string) tea.Cmd { return m.abort() }},
		{"reload", text{}, text{"Reload mogud plugins and config for every client (listen and backends need a restart)", "为所有客户端重载 mogud 插件与配置（监听地址和后端需重启）"}, (*Model).reload},
		{"terminal", text{}, text{"Show/hide the terminal (local daemon only)", "显示/隐藏终端（仅限本机 daemon）"}, func(m *Model, arg string) tea.Cmd {
			if arg != "" {
				return m.warn(m.tr("/terminal takes no arguments", "/terminal 不接受参数"))
			}
			return m.toggleTerminal()
		}},
		{"setting", text{"[group]", "[分组]"}, text{"Settings: appearance, Dashboard, quota, terminal, plugins and connection", "设置：外观、首页、额度、终端、插件与连接"}, (*Model).openSettings},
		{"help", text{}, text{"Key bindings and commands", "快捷键与命令速查"}, func(m *Model, _ string) tea.Cmd { return m.openHelp() }},
		{"quit", text{}, text{"Quit the client (the daemon and tasks keep running)", "退出客户端（daemon 与任务继续运行）"}, func(m *Model, _ string) tea.Cmd { return m.quit() }},
	}
}

var summaryCommand = command{"summary", text{}, text{"Show the current session summary", "查看当前会话摘要"}, func(m *Model, _ string) tea.Cmd { return m.openSummary() }}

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

// slash runs a client or daemon command; ok is false for text that goes to Pi.
func (m *Model) slash(text string) (tea.Cmd, bool) {
	if !strings.HasPrefix(text, "/") {
		return nil, false
	}
	text = strings.TrimPrefix(text, "/")
	if cmd, ok := m.pluginSlash(text); ok {
		return cmd, true
	}
	name, arg, _ := strings.Cut(text, " ")
	c, ok := m.findBuiltin(name)
	if !ok && name == summaryCommand.name {
		// Older daemons may already expose /summary through Pi. Otherwise
		// consume the explicit command locally rather than sending a prompt.
		for _, cmd := range m.cur.offlineCommands() {
			if cmd.Name == name {
				return nil, false
			}
		}
		c = summaryCommand
	} else if !ok {
		return nil, false
	}
	// The command text is not a draft: clear it first, so a command that
	// looks at the input (/close asks before discarding one) sees it empty.
	m.cur.setDraft("")
	return c.run(m, strings.TrimSpace(arg)), true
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
