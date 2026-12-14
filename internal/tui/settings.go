package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// ---- settings (/setting) ----

// openSettings is the entry point for client preferences. Theme previews
// live inside this popup; leaving the Dashboard editor also returns here.
func (m *Model) openSettings(selected string) tea.Cmd {
	p := m.findPopup("setting")
	if p == nil {
		p = newPopup(kindList, "")
		p.tag = "setting"
		p.choose = func(m *Model, o option) tea.Cmd { return m.chooseSetting(p, o.value) }
		m.push(p)
	}
	m.refreshSettings(p, selected)
	return nil
}

func (m *Model) refreshSettings(p *popup, selected string) {
	if selected == "" {
		o, _ := p.chosen()
		selected = o.value
	}
	side := render.Variant(m.opts.SidebarRight, m.tr("Right", "右侧"), m.tr("Left", "左侧"))
	layout := m.opts.Dashboard.Normalized()
	shown := 0
	for _, w := range layout {
		if !w.Hidden {
			shown++
		}
	}
	p.title = m.tr("Settings", "设置")
	p.options = []option{
		{value: "theme", label: m.tr("Theme", "主题"), detail: m.opts.ThemeName, hint: m.tr("Browse color palettes", "浏览配色方案")},
		{value: "sidebar", label: m.tr("Sidebar position", "侧栏位置"), detail: side, hint: m.tr("Dock the sidebar on either edge", "切换侧栏停靠方向")},
		{value: "dashboard", label: "Dashboard", detail: fmt.Sprintf(m.tr("%d/%d widgets shown", "显示 %d/%d 个组件"), shown, len(layout)), hint: m.tr("Show, hide or reorder widgets", "选择要显示的组件并调整顺序")},
		{value: "language", label: m.tr("Language", "语言"), detail: languageName(m.language), hint: m.tr("Switch the interface language", "切换界面显示语言")},
		{value: "messages", label: m.tr("Message style", "消息列表样式"), detail: m.messageStyleName(), hint: m.tr("Cycle conversation layouts", "切换对话消息的排版")},
		{value: "links", label: m.tr("File and link clicks", "点击文件和链接"), detail: m.linkClickName(m.opts.LinkClick), hint: m.tr("Choose what a click does", "选择单击时打开还是复制")},
		{value: "terminal", label: m.tr("Terminal", "终端"), detail: m.terminalModeName(), hint: m.tr("Terminal mode and floating size", "终端类型与悬浮尺寸")},
		{value: "plugins", label: m.tr("Plugins", "插件"), detail: m.tr("Lua plugins", "Lua 插件"), hint: m.tr("Manage plugins for all clients of this daemon", "管理当前 daemon 的插件，启停影响所有客户端")},
	}
	p.selected = 0
	p.selectValue(selected)
	p.help = m.keyLabel("tui.select.confirm") + m.tr(" open/switch · ", " 打开/切换 · ") + m.keyLabel("tui.select.cancel") + m.tr(" close", " 关闭")
}

// settingDetailRows fits the theme sample below the value and its hint.
const settingDetailRows = 10

func (m *Model) settingDetails(o option, width, height int) []string {
	t := m.opts.Theme
	var rows []string
	for _, s := range wrapText(line(o.detail), width) {
		rows = append(rows, bold(s, t.Accent))
	}
	rows = paintWrapped(append(rows, ""), o.hint, width, t.Muted)
	if len(rows)+1 >= height {
		return rows
	}
	rows = append(rows, "")
	var extra string
	switch o.value {
	case "theme":
		sample := m.themeSample()
		if len(rows)+len(sample) <= height {
			return append(rows, sample...)
		}
		return append(rows, paint("■■ ", t.Accent)+paint("■■ ", t.Text)+paint("■■ ", t.Muted)+paint("■■", t.Success))
	case "dashboard":
		var widgets []string
		for _, widget := range m.opts.Dashboard.Normalized() {
			if !widget.Hidden {
				widgets = append(widgets, m.dashboardWidgetName(widget.ID))
			}
		}
		extra = strings.Join(widgets, " · ")
	case "sidebar":
		extra = m.keyLabel("mogu.sidebar.toggle") + m.tr("  Show/hide sidebar", "  显示/隐藏侧栏")
	case "plugins":
		extra = m.tr("Open a plugin to change its status or local settings", "打开插件可调整启用状态和该插件的本机设置")
	case "language":
		extra = m.tr("Switch to: ", "切换到：") + languageName(m.nextLanguage())
	case "links":
		extra = m.tr("Switch to: ", "切换到：") + m.linkClickName(m.nextLinkClick())
	case "messages":
		switch t.MessageStyle {
		case config.MessageStyle2:
			extra = m.tr("Borderless messages with soft backgrounds", "无边框，使用柔和的背景色")
		case config.MessageStyle3:
			extra = m.tr("Left markers and highlighted user messages", "左侧标记发言者，高亮用户消息")
		default:
			extra = m.tr("Bordered messages", "消息带边框")
		}
	case "terminal":
		extra = fmt.Sprintf(m.tr("Floating size: %d%% × %d%%", "悬浮尺寸：%d%% × %d%%"), m.opts.TerminalWidth, m.opts.TerminalHeight)
		extra += "\n" + m.keyLabel("mogu.terminal.toggle") + m.tr("  Show/hide terminal", "  显示/隐藏终端")
	}
	return paintWrapped(rows, extra, width, t.Text)
}

// messageStyleName describes the message list style.
func (m *Model) messageStyleName() string {
	style := slices.Index(config.MessageStyles(), m.opts.Theme.MessageStyle)
	return "style " + itoa(max(1, style+1))
}

func (m *Model) nextLanguage() i18n.Language {
	return render.Variant(m.language == i18n.Chinese, i18n.English, i18n.Chinese)
}

func (m *Model) nextLinkClick() string {
	return render.Variant(m.opts.LinkClick == config.LinkClickCopy, config.LinkClickOpen, config.LinkClickCopy)
}

// linkClickName describes what clicking a file or link does.
func (m *Model) linkClickName(mode string) string {
	if mode == config.LinkClickCopy {
		return m.tr("Copy to the clipboard", "复制到剪贴板")
	}
	return m.tr("Open (browser / $EDITOR)", "打开（浏览器 / $EDITOR）")
}

func (m *Model) chooseSetting(p *popup, value string) tea.Cmd {
	var cmd tea.Cmd
	switch value {
	case "theme":
		return m.settingsThemes(p)
	case "dashboard":
		return m.settingsDashboard(p)
	case "sidebar":
		cmd = m.sidebarCommand(render.Variant(m.opts.SidebarRight, "left", "right"))
	case "plugins":
		return m.settingsPlugins(p)
	case "language":
		next := m.nextLanguage()
		m.setLanguage(next)
		if err := config.SaveLanguage(next); err != nil {
			m.fail(m.tr("Language switched, but saving failed: ", "语言已切换，但保存失败：") + err.Error())
		} else {
			m.notice(m.tr("Language saved: ", "语言已保存：") + languageName(next))
		}
	case "links":
		m.opts.LinkClick = m.nextLinkClick()
		m.settingSaved(config.SaveLinkClick(m.opts.LinkClick), m.tr("Clicking files and links: ", "点击文件和链接：")+m.linkClickName(m.opts.LinkClick))
	case "terminal":
		return m.settingsTerminal(p)
	case "messages":
		styles := config.MessageStyles()
		next := styles[(slices.Index(styles, m.opts.Theme.MessageStyle)+1)%len(styles)]
		m.setMessageStyle(next)
		m.settingSaved(config.SaveMessageStyle(next), m.tr("Message style: ", "消息列表样式：")+m.messageStyleName())
	default:
		return nil
	}
	m.push(p) // choosing popped the list; stay on the same row
	m.refreshSettings(p, value)
	return cmd
}

// settingsArrow moves between menu levels: right only opens a row that has
// its own page, never a switch or an action; left goes back like Esc but
// never closes the top-level menu.
func (m *Model) settingsArrow(p *popup, right bool) tea.Cmd {
	if !right {
		if p.settingsNav == nil {
			return nil
		}
		return m.closePopup(p)
	}
	o, ok := p.chosen()
	if !ok || o.disabled || p.choose == nil || !m.settingOpens(p, o) {
		return nil
	}
	m.pop(p)
	return p.choose(m, o)
}

func (m *Model) settingOpens(p *popup, o option) bool {
	switch page := p.stash.(type) {
	case nil:
		return o.value == "theme" || o.value == "dashboard" || o.value == "terminal" || o.value == "plugins"
	case *dashboardPage:
		return o.value == dashboardWelcomeID
	case *pluginsPage:
		_, plugin := o.data.(proto.PluginInfo)
		return page.list == nil && plugin
	}
	return false
}

func (m *Model) settingSaved(err error, notice string) {
	if err != nil {
		m.fail(m.tr("Switched, but saving failed: ", "已切换，但保存失败：") + err.Error())
	} else {
		m.notice(notice)
	}
}

// Keep the main list and its viewport intact while the same popup routes
// input to the right column. A section must not reuse the menu's backing array.
func (p *popup) settingPage(id string, page any) func(*Model) tea.Cmd {
	choose := p.choose
	p.settingsNav = &popup{options: p.options, selected: p.selected, top: p.top}
	p.options = nil
	p.stash, p.selected, p.top = page, 0, 0
	return func(m *Model) tea.Cmd {
		p.stash, p.cancel, p.extra, p.move, p.choose = nil, nil, nil, nil, choose
		if page == m.themePreview {
			m.themePreview = nil
		}
		p.top, p.settingsNav = p.settingsNav.top, nil
		m.refreshSettings(p, id)
		m.push(p)
		return nil
	}
}

// settingsWindow keeps the selected row inside the scrollable list.
func (p *popup) settingsWindow(width, y, room int) popupGeom {
	n := min(len(p.options), room)
	p.top = max(0, min(p.top, len(p.options)-n))
	p.top = max(p.selected-n+1, min(p.top, p.selected))
	return popupGeom{active: true, w: width, optionY: y, rows: n, first: p.top}
}
