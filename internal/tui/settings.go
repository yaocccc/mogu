package tui

import (
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/version"
)

// ---- settings (/setting) ----

type settingsState struct {
	group string
}

func (m *Model) settingGroups() []pickerFilter {
	return []pickerFilter{
		{"appearance", m.tr("Appearance", "外观")},
		{"quota", m.tr("Quota", "额度")},
		{"plugins", m.tr("Plugins", "插件")},
		{"delegates", m.tr("Subagents", "子会话")},
		{"connection", m.tr("Connection", "连接")},
		{"backend-tools", m.tr("Backend tools", "后端工具")},
	}
}

func (m *Model) openSettings(group string) tea.Cmd {
	p := m.findPopup("setting")
	if p == nil {
		p = newPopup(kindList, "")
		p.tag, p.settings = "setting", &settingsState{}
	}
	return m.switchSettings(p, strings.ToLower(strings.TrimSpace(group)))
}

func (m *Model) cycleSettings(p *popup, step int) tea.Cmd {
	return m.switchSettings(p, nextFilter(m.settingGroups(), p.settings.group, step))
}

func (m *Model) switchSettings(p *popup, group string) tea.Cmd {
	return m.leaveSettings(p, func() tea.Cmd { return m.showSettingsGroup(p, group) })
}

// Returning to the catalog and switching groups share the same discard guard.
func (m *Model) leaveSettings(p *popup, next func() tea.Cmd) tea.Cmd {
	d, ok := p.stash.(*daemonSettingsPage)
	if !ok || d.delegate == nil {
		return next()
	}
	if d.busy {
		return m.notice(m.tr("Syncing…", "同步中…"))
	}
	e, version := d.delegate, p.version
	if m.top() != p {
		return nil
	}
	var original proto.DelegateProfile
	if e.before != nil {
		original = *e.before
	}
	leave := func(m *Model) tea.Cmd {
		// A refresh during confirmation can replace the target catalog row.
		if m.top() != p || p.stash != d || d.delegate != e || d.busy || p.version != version {
			return nil
		}
		return next()
	}
	if e.after == original {
		return leave(m)
	}
	confirm := m.confirm("", m.tr("Discard profile changes?", "放弃配置修改？"), e.host, leave)
	confirm.selected, confirm.options[0].label = 1, m.tr("Discard", "放弃")
	return nil
}

// Back restores the catalog, including its scroll position, through the same
// cancel hook as Esc. Clicking a different entry then opens it, never a switch.
func (m *Model) backSettings(p *popup, entry *option) tea.Cmd {
	if !settingDetail(p) {
		return nil
	}
	if entry == nil {
		return m.leaveSettings(p, func() tea.Cmd { return m.closePopup(p) })
	}
	d, ok := p.stash.(*daemonSettingsPage)
	if !ok || d.list == nil || entry.disabled || d.busy {
		return nil
	}
	for i := range d.list.options {
		if &d.list.options[i] != entry {
			continue
		}
		current := i == d.list.selected
		if e := d.delegate; e != nil && e.before != nil {
			current = entry.data == *e.before
		}
		return m.leaveSettings(p, func() tea.Cmd {
			cmd := m.closePopup(p)
			if current {
				return cmd
			}
			p.moveTo(m, i)
			if d.read == proto.MethodDelegatesList {
				// The last frame may be the small discard dialog, not the
				// settings frame. Opening a profile never writes a setting.
				return m.chooseDelegate(p, d, *entry)
			}
			return m.chooseOption(p, *entry)
		})
	}
	return nil // stale frame
}

// Every group builds its own options and handlers in the same popup. Never
// apply the old group's preview or dispatch an old handler on a new group.
func (m *Model) showSettingsGroup(p *popup, group string) tea.Cmd {
	m.pop(p)
	m.settleThemePreview()
	p.options, p.stash, p.selected, p.top = nil, nil, 0, 0
	p.choose, p.cancel, p.move, p.extra = nil, nil, nil, nil
	p.settings.group = group
	switch group {
	case "delegates":
		return m.openDaemonSettings(p, &daemonSettingsPage{read: proto.MethodDelegatesList})
	case "backend-tools":
		return m.settingsBackendTools(p)
	case "quota":
		return m.settingsUsage(p)
	case "plugins":
		return m.settingsPlugins(p)
	case "connection":
		p.title = m.tr("Settings / Connection", "设置 / 连接")
		p.help = m.keyLabel("tui.select.confirm") + m.tr(" manage", " 管理")
		state, host := m.tr("Disconnected", "未连接"), ""
		info := m.sidebarScope().info
		if m.workspaceOnline() {
			state, host = m.tr("Connected", "已连接"), line(info.Hostname)
		}
		builds := "mogu " + version.Build()
		if m.workspaceOnline() && info.Version != "" {
			builds += "\nmogud " + line(info.Version)
			if rev := line(info.BuildRevision); rev != "" {
				builds += " · " + rev
			}
		}
		p.options = []option{{value: "daemon", label: m.tr("Manage daemons", "管理 daemon…"), detail: state,
			hint: strings.TrimSpace(host + "\n" + builds + "\n" + m.tr("Switch or add a daemon", "切换或添加 daemon"))}}
		p.choose = func(m *Model, _ option) tea.Cmd { m.openDaemonMenu(); return nil }
	default:
		p.settings.group = "appearance"
		p.choose = func(m *Model, o option) tea.Cmd { return m.chooseSetting(p, o.value) }
		m.refreshSettings(p, group)
	}
	m.push(p)
	return nil
}

func (m *Model) refreshSettings(p *popup, selected string) {
	p.title = m.tr("Settings / Appearance", "设置 / 外观")
	p.options = []option{
		{value: "theme", label: m.tr("Theme", "主题"), detail: m.opts.ThemeName, hint: m.tr("Browse color palettes", "浏览配色方案")},
		{value: "language", label: m.tr("Language", "语言"), detail: languageName(m.opts.Theme.Language), hint: m.tr("Switch the interface language", "切换界面显示语言")},
		{value: "messages", label: m.tr("Message style", "消息列表样式"), detail: m.messageStyleName(), hint: m.tr("Cycle conversation layouts", "切换对话消息的排版")},
		{value: "links", label: m.tr("Click behavior", "点击文件和链接"), detail: m.linkClickName(m.opts.LinkClick), hint: m.tr("Choose how to handle files and links", "选择单击时打开还是复制")},
	}
	p.selected = 0
	p.selectValue(selected)
	p.help = m.keyLabel("tui.select.confirm") + m.tr(" open/switch · ", " 打开/切换 · ") + m.keyLabel("tui.select.cancel") + m.tr(" close", " 关闭")
}

// Keep the frame stationary across groups, including the taller profile form.
const settingDetailRows = 14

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
	}
	return paintWrapped(rows, extra, width, t.Text)
}

// messageStyleName describes the message list style.
func (m *Model) messageStyleName() string {
	style := slices.Index(config.MessageStyles(), m.opts.Theme.MessageStyle)
	return "style " + strconv.Itoa(max(1, style+1))
}

func (m *Model) nextLanguage() i18n.Language {
	return render.Variant(m.opts.Theme.Language == i18n.Chinese, i18n.English, i18n.Chinese)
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
	switch value {
	case "theme":
		return m.settingsThemes(p)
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
	return nil
}

// settingDetail reports a page that Esc returns from rather than closes.
func settingDetail(p *popup) bool {
	if d, ok := p.stash.(*daemonSettingsPage); ok {
		return d.list != nil
	}
	_, theme := p.stash.(*themePage)
	return theme
}

func (m *Model) settingSaved(err error, notice string) {
	if err != nil {
		m.fail(m.tr("Switched, but saving failed: ", "已切换，但保存失败：") + err.Error())
	} else {
		m.notice(notice)
	}
}

// settingsWindow keeps the selected row inside the scrollable list.
func (p *popup) settingsWindow(width, y, room int) popupGeom {
	n := min(len(p.options), room)
	p.top = max(0, min(p.top, len(p.options)-n))
	p.top = max(p.selected-n+1, min(p.top, p.selected))
	return popupGeom{active: true, w: width, optionY: y, rows: n, first: p.top}
}
