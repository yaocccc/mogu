package tui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

// ---- settings (/setting) ----

// openSettings gathers the client's display preferences (theme, sidebar
// position, Dashboard, language) in one list. The theme and Dashboard entries
// open the same panels as /theme and /dashboard; leaving those with Esc
// returns here. The sidebar and language entries switch in place and save.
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
		if o, ok := p.chosen(); ok {
			selected = o.value
		}
	}
	side := m.tr("Left", "左侧")
	if m.opts.SidebarRight {
		side = m.tr("Right", "右侧")
	}
	layout := m.opts.Dashboard.Normalized()
	shown := 0
	for _, w := range layout {
		if !w.Hidden {
			shown++
		}
	}
	p.title = m.tr("Settings", "设置")
	p.options = []option{
		{value: "theme", label: m.tr("Theme", "主题"), detail: m.opts.ThemeName},
		{value: "sidebar", label: m.tr("Sidebar position", "侧栏位置"), detail: side},
		{value: "dashboard", label: "Dashboard", detail: fmt.Sprintf(m.tr("%d/%d widgets shown", "显示 %d/%d 个组件"), shown, len(layout))},
		{value: "language", label: m.tr("Language", "语言"), detail: languageName(m.language)},
		{value: "messages", label: m.tr("Message style", "消息列表样式"), detail: m.messageStyleName()},
		{value: "links", label: m.tr("Clicking files and links", "点击文件和链接"), detail: m.linkClickName()},
	}
	p.selected = 0
	p.selectValue(selected)
	p.help = m.tr("Enter open/switch · ", "Enter 打开/切换 · ") + m.keyLabel("tui.select.cancel") + m.tr(" close", " 关闭")
}

// messageStyleName describes the message list style.
func (m *Model) messageStyleName() string {
	switch m.opts.Theme.MessageStyle {
	case config.MessageStyle2:
		return "style 2"
	case config.MessageStyle3:
		return "style 3"
	}
	return "style 1"
}

// linkClickName describes what clicking a file or link does.
func (m *Model) linkClickName() string {
	if m.opts.LinkClick == config.LinkClickCopy {
		return m.tr("Copy to the clipboard", "复制到剪贴板")
	}
	return m.tr("Open (browser / $EDITOR)", "打开（浏览器 / $EDITOR）")
}

func (m *Model) chooseSetting(p *popup, value string) tea.Cmd {
	back := func(m *Model) tea.Cmd { return m.openSettings(value) }
	switch value {
	case "theme":
		cmd := m.openThemes()
		if t := m.findPopup("theme"); t != nil {
			restore := t.cancel
			t.cancel = func(m *Model) tea.Cmd { return tea.Batch(restore(m), back(m)) }
		}
		return cmd
	case "sidebar":
		next := "right"
		if m.opts.SidebarRight {
			next = "left"
		}
		cmd := m.sidebarCommand(next)
		m.push(p) // choosing popped the list; stay on the same row
		m.refreshSettings(p, value)
		return cmd
	case "language":
		next := i18n.Chinese
		if m.language == i18n.Chinese {
			next = i18n.English
		}
		m.setLanguage(next)
		if err := config.SaveLanguage(next); err != nil {
			m.fail(m.tr("Language switched, but saving failed: ", "语言已切换，但保存失败：") + err.Error())
		} else {
			m.notice(m.tr("Language saved: ", "语言已保存：") + languageName(next))
		}
		m.push(p) // choosing popped the list; stay on the same row
		m.refreshSettings(p, value)
		return nil
	case "links":
		next := config.LinkClickCopy
		if m.opts.LinkClick == config.LinkClickCopy {
			next = config.LinkClickOpen
		}
		m.opts.LinkClick = next
		if err := config.SaveLinkClick(next); err != nil {
			m.fail(m.tr("Switched, but saving failed: ", "已切换，但保存失败：") + err.Error())
		} else {
			m.notice(m.tr("Clicking files and links: ", "点击文件和链接：") + m.linkClickName())
		}
		m.push(p) // choosing popped the list; stay on the same row
		m.refreshSettings(p, value)
		return nil
	case "messages":
		styles := config.MessageStyles()
		next := styles[0]
		for i, s := range styles {
			if s == m.opts.Theme.MessageStyle {
				next = styles[(i+1)%len(styles)]
			}
		}
		m.setMessageStyle(next)
		if err := config.SaveMessageStyle(next); err != nil {
			m.fail(m.tr("Switched, but saving failed: ", "已切换，但保存失败：") + err.Error())
		} else {
			m.notice(m.tr("Message style: ", "消息列表样式：") + m.messageStyleName())
		}
		m.push(p) // choosing popped the list; stay on the same row
		m.refreshSettings(p, value)
		return nil
	case "dashboard":
		cmd := m.openDashboardSettings("")
		if d := m.findPopup("dashboard"); d != nil {
			d.cancel = back
		}
		return cmd
	}
	return nil
}
