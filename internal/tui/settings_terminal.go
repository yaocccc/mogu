package tui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// terminalPage groups the terminal's mode and floating size on one page.
// Every change saves at once; Esc returns to the settings list.
type terminalPage struct{}

func (m *Model) settingsTerminal(p *popup) tea.Cmd {
	p.cancel = p.settingPage("terminal", &terminalPage{})
	p.choose = func(m *Model, o option) tea.Cmd {
		m.push(p) // choosing popped the page; stay on the same row
		switch o.value {
		case "terminalMode":
			m.opts.TerminalMode = render.Variant(m.opts.TerminalMode == config.TerminalPane, config.TerminalFloating, config.TerminalPane)
			m.settingSaved(config.SaveTerminalMode(m.opts.TerminalMode), m.tr("Terminal mode: ", "终端类型：")+m.terminalModeName())
		default:
			// Enter steps up and wraps; [ ] stop at the bounds.
			cur := m.terminalPercent(o.value)
			m.setTerminalSize(o.value, render.Variant(cur >= config.MaxTerminalPercent, config.MinTerminalPercent, cur+5))
		}
		m.refreshTerminalSettings(p, o.value)
		return nil
	}
	p.extra = func(m *Model, p *popup, chord string) (tea.Cmd, bool) {
		o, _ := p.chosen()
		if !isTerminalSizeSetting(o.value) || (chord != "[" && chord != "]") {
			return nil, false
		}
		m.setTerminalSize(o.value, m.terminalPercent(o.value)+render.Variant(chord == "]", 5, -5))
		m.refreshTerminalSettings(p, o.value)
		return nil, true
	}
	m.refreshTerminalSettings(p, "")
	m.push(p)
	return nil
}

func (m *Model) refreshTerminalSettings(p *popup, selected string) {
	p.title = m.tr("Settings / Terminal", "设置 / 终端")
	p.help = m.keyLabel("tui.select.confirm") + m.tr(" change · ", " 调整 · ") + m.keyLabel("tui.select.cancel") + m.tr(" back", " 返回")
	size := m.tr("Floating only · ", "仅悬浮模式 · ") + itoa(config.MinTerminalPercent) + "–" + itoa(config.MaxTerminalPercent) + "%"
	p.options = []option{
		{value: "terminalMode", label: m.tr("Mode", "类型"), detail: m.terminalModeName(), hint: m.tr("Float above the interface or replace the messages and editor", "悬浮显示，或替换消息区和输入框")},
		{value: "terminalWidth", label: m.tr("Width", "宽度"), detail: itoa(m.opts.TerminalWidth) + "%", hint: size},
		{value: "terminalHeight", label: m.tr("Height", "高度"), detail: itoa(m.opts.TerminalHeight) + "%", hint: size},
	}
	p.selected = 0
	p.selectValue(selected)
}

func (m *Model) terminalModeName() string {
	return render.Variant(m.opts.TerminalMode == config.TerminalPane, m.tr("Replace message area", "替换消息区"), m.tr("Floating", "悬浮"))
}

func isTerminalSizeSetting(value string) bool {
	return value == "terminalWidth" || value == "terminalHeight"
}

func (m *Model) terminalPercent(value string) int {
	return render.Variant(value == "terminalWidth", m.opts.TerminalWidth, m.opts.TerminalHeight)
}

// setTerminalSize saves one dimension of the floating window.
func (m *Model) setTerminalSize(value string, percent int) {
	percent = max(config.MinTerminalPercent, min(config.MaxTerminalPercent, percent))
	if percent == m.terminalPercent(value) {
		return
	}
	label := m.tr("Terminal height: ", "终端高度：")
	if value == "terminalWidth" {
		m.opts.TerminalWidth, label = percent, m.tr("Terminal width: ", "终端宽度：")
	} else {
		m.opts.TerminalHeight = percent
	}
	m.settingSaved(config.SaveTerminalSize(m.opts.TerminalWidth, m.opts.TerminalHeight), label+itoa(percent)+"%")
}
