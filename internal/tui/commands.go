package tui

import (
	"fmt"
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
var builtins, allBuiltins []command

func init() {
	builtins = []command{
		{"new", text{}, text{"New session (a local draft; the session file is created on first send)", "新建会话（本地草稿，首次发送时才创建会话文件）"}, func(m *Model, _ string) tea.Cmd { return m.newDraft() }},
		{"project", text{}, text{"Choose, add or manage projects in the sidebar", "在侧栏选择、添加或管理项目"}, func(m *Model, _ string) tea.Cmd { return m.openProjectPicker() }},
		{"cd", text{}, text{"Same as /project", "同 /project"}, func(m *Model, _ string) tea.Cmd { return m.openProjectPicker() }},
		{"resume", text{}, text{"Browse and resume past sessions", "浏览并恢复历史会话"}, func(m *Model, _ string) tea.Cmd { return m.openResume(false) }},
		{"load-item", text{"<number>", "<编号>"}, text{"Load a large item from its numbered placeholder", "按占位提示的编号加载大条目"}, (*Model).loadHistoryItem},
		{"sessions", text{}, text{"Same as /resume", "同 /resume"}, func(m *Model, _ string) tea.Cmd { return m.openResume(false) }},
		{"model", text{}, text{"Open the model panel (model, thinking level, Fastmode)", "打开模型面板（模型、思考档位、Fastmode）"}, func(m *Model, _ string) tea.Cmd { return m.openFooter(m.cur) }},
		{"thinking", text{"[level]", "[档位]"}, text{"Open the model panel; with an argument, set the thinking level", "打开模型面板；带参数时直接设置思考档位"}, func(m *Model, arg string) tea.Cmd {
			if arg == "" {
				return m.openFooter(m.cur)
			}
			if m.routes {
				return m.routeLevel(m.cur, arg)
			}
			if m.cur.offline() {
				if arg == actCycle {
					return m.cyclePreview(m.cur, proto.MethodSessionThinkingLevels, 1)
				}
				return m.stageThinking(m.cur, arg)
			}
			return m.setThinking(m.sid(), arg)
		}},
		{"name", text{"<name>", "<名称>"}, text{"Rename the current session", "重命名当前会话"}, func(m *Model, arg string) tea.Cmd {
			if arg == "" {
				return m.askRename(m.cur.target())
			}
			return m.rename(m.cur.target(), arg)
		}},
		{"rename", text{}, text{"Rename the current session", "重命名当前会话"}, func(m *Model, _ string) tea.Cmd { return m.askRename(m.cur.target()) }},
		{"fork", text{}, text{"Fork from a turn into a new session (opens in a new tab)", "从某一轮分叉出新会话（在新标签打开）"}, func(m *Model, _ string) tea.Cmd { return m.openForkPicker() }},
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
		{"setting", text{}, text{"Settings: theme, sidebar position, Dashboard and language", "统一设置主题、侧栏位置、Dashboard 与语言"}, func(m *Model, _ string) tea.Cmd { return m.openSettings("") }},
		{"help", text{}, text{"Key bindings and commands", "快捷键与命令速查"}, func(m *Model, _ string) tea.Cmd { return m.openHelp() }},
		{"hotkeys", text{}, text{"Same as /help", "同 /help"}, func(m *Model, _ string) tea.Cmd { return m.openHelp() }},
		{"quit", text{}, text{"Quit the client (the daemon and tasks keep running)", "退出客户端（daemon 与任务继续运行）"}, func(m *Model, _ string) tea.Cmd { return m.quit() }},
	}
	allBuiltins = append(builtins[:len(builtins):len(builtins)], []command{
		{"fast", text{"[on|off]", "[on|off]"}, text{"Toggle Codex fast speed", "切换 Codex 快速档"}, func(m *Model, arg string) tea.Cmd { return m.speedCommand("fast", arg) }},
		{"ultrafast", text{"[on|off]", "[on|off]"}, text{"Toggle Codex ultrafast speed", "切换 Codex 超快速档"}, func(m *Model, arg string) tea.Cmd { return m.speedCommand("ultrafast", arg) }},
		{"recover-input", text{"[ID]", "[ID]"}, text{"Retrieve uncertain input without sending", "取回结果未知的输入，不发送"}, (*Model).recoverInput},
		{"cancel-next", text{"[ID]", "[ID]"}, text{"Cancel a queued input", "撤回排队输入"}, func(m *Model, arg string) tea.Cmd { return m.routeCommand(m.cur, "cancel-next", arg) }},
		{"ack-operation", text{"ID", "ID"}, text{"Acknowledge uncertainty without resending", "确认已知悉不确定结果（不重发）"}, func(m *Model, arg string) tea.Cmd { return m.routeCommand(m.cur, "ack-operation", arg) }},
	}...)
}

func routeOnlyCommand(name string) bool {
	return name == "fast" || name == "ultrafast" || name == "cancel-next" || name == "ack-operation"
}
func findBuiltin(name string) (command, bool) {
	for _, c := range allBuiltins {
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
	c, ok := findBuiltin(name)
	if !ok || !m.routes && routeOnlyCommand(name) {
		return nil, false
	}
	if name == "fast" || name == "ultrafast" {
		if r, _ := m.selectedRoute(m.cur); r.RouteID != "" && r.Provider != "codex" && len(r.Speeds) == 0 {
			return nil, false
		}
	}
	// The command text is not a draft: clear it first, so a command that
	// looks at the input (/close asks before discarding one) sees it empty.
	m.cur.editor.SetValue("")
	m.cur.comp = completion{}
	return c.run(m, strings.TrimSpace(arg)), true
}

func (m *Model) abort() tea.Cmd {
	if !m.requireSession() {
		return nil
	}
	p := proto.SessionRef{Session: m.sid()}
	if m.routes {
		p.BindingEpoch = m.cur.stopEpoch()
		p.Operation = m.cur.runningOperation()
	}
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
