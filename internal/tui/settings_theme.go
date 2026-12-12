package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render/frame"
)

// Moving through the list previews each palette on the whole client; only
// confirming saves it, and leaving restores the theme the page opened with.
type themePage struct {
	palettes map[string]config.Theme
	theme    config.Theme
	name     string
}

func (m *Model) settingsThemes(p *popup) tea.Cmd {
	page := &themePage{palettes: map[string]config.Theme{}, theme: m.opts.Theme, name: m.opts.ThemeName}
	p.options = nil
	for _, name := range config.ThemeNames() {
		palette, err := config.LoadTheme(name)
		if err != nil {
			m.fail(err.Error())
			m.refreshSettings(p, "theme")
			m.push(p)
			return nil
		}
		page.palettes[name] = palette
		p.options = append(p.options, option{label: name, value: name, current: name == m.opts.ThemeName})
	}
	m.themePreview = page
	back := p.settingPage("theme", page)
	p.title = m.tr("Settings / Theme", "设置 / 主题")
	p.help = m.keyLabel("tui.select.confirm") + m.tr(" apply · ", " 应用 · ") + m.keyLabel("tui.select.cancel") + m.tr(" back", " 返回")
	p.selectValue(m.opts.ThemeName)
	p.move = func(m *Model, p *popup) {
		if o, ok := p.chosen(); ok && o.value != m.opts.ThemeName {
			m.setTheme(page.palettes[o.value], o.value)
		}
	}
	p.cancel = func(m *Model) tea.Cmd {
		m.setTheme(page.theme, page.name)
		return back(m)
	}
	p.choose = func(m *Model, o option) tea.Cmd {
		if err := config.SaveTheme(o.value); err != nil {
			m.fail(m.tr("Could not save theme: ", "保存主题失败：") + err.Error())
			m.push(p)
			return nil
		}
		m.setTheme(page.palettes[o.value], o.value)
		m.notice(m.tr("Theme saved: ", "主题已保存：") + o.value)
		return back(m)
	}
	m.push(p)
	return nil
}

// settleThemePreview restores the theme when the page went away without
// Enter or Esc (a click elsewhere, a disconnect), so a preview never sticks.
func (m *Model) settleThemePreview() {
	page := m.themePreview
	if page == nil || slices.ContainsFunc(m.modals, func(p *popup) bool { return p.stash == page }) {
		return
	}
	m.themePreview = nil
	m.setTheme(page.theme, page.name)
}

func (m *Model) themeSample(label string, palette config.Theme, w int) []string {
	rows := []string{"╭" + strings.Repeat("─", w-2) + "╮"}
	for _, s := range []string{
		bold(label, palette.Accent),
		paint(m.tr("You · Hello", "你 · 你好"), palette.Text),
		paint(m.tr("Assistant · Hello!", "助手 · 你好！"), palette.Muted),
		paint(m.tr("✓ Ready", "✓ 就绪"), palette.Success),
	} {
		rows = append(rows, "│"+fit(" "+s, w-2)+"│")
	}
	rows = append(rows, "╰"+strings.Repeat("─", w-2)+"╯")
	return frame.Gradient("popup", rows, w, palette)
}
