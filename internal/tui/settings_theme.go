package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render/frame"
)

// Only the sample uses these palettes. The rest of the client keeps its
// applied theme until the user confirms a selection.
type themePage struct{ palettes map[string]config.Theme }

func (m *Model) settingsThemes(p *popup) tea.Cmd {
	page := &themePage{palettes: map[string]config.Theme{}}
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
	p.stash = page
	p.title = m.tr("Settings / Theme", "设置 / 主题")
	p.help = m.keyLabel("tui.select.confirm") + m.tr(" apply · ", " 应用 · ") + m.keyLabel("tui.select.cancel") + m.tr(" back", " 返回")
	p.selected, p.top = 0, 0
	p.selectValue(m.opts.ThemeName)
	originalChoose := p.choose
	back := func(m *Model) tea.Cmd {
		p.stash, p.cancel, p.choose = nil, nil, originalChoose
		p.top = 0
		m.refreshSettings(p, "theme")
		m.push(p)
		return nil
	}
	p.cancel = back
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

func (m *Model) renderThemePage(p *popup, page *themePage, w, h int) ([]string, popupGeom) {
	if w < 24 || h < 7 {
		return m.compactPopup(p, w, h, p.visible())
	}
	bw := min(100, w-2)
	inner := bw - 4
	wide := bw >= 65 && h >= 11
	row := func(s string) string { return "│ " + fit(s, inner) + " │" }
	palette := page.palettes[p.options[p.selected].value]
	t := m.opts.Theme
	rows := []string{"╭" + strings.Repeat("─", bw-2) + "╮", row(bold(p.title, t.Accent))}
	listW := inner
	extra := 0
	if wide {
		listW = inner / 2
		rows = append(rows, row(fit(paint(m.tr("Palette", "配色方案"), t.Muted), listW)+" │ "+bold(m.tr("Preview", "预览"), palette.Accent)))
	} else {
		extra = 1
	}
	n := min(len(p.options), h-len(rows)-2-extra, 14)
	p.top = max(0, min(p.top, len(p.options)-n))
	p.top = max(p.selected-n+1, min(p.top, p.selected))
	g := popupGeom{active: true, w: bw, optionY: len(rows), first: p.top, rows: n}
	sampleW := inner - listW - 3
	var sample []string
	if wide {
		g.optionRight = 2 + listW
		sample = []string{"╭" + strings.Repeat("─", sampleW-2) + "╮"}
		for _, s := range []string{bold(p.options[p.selected].label, palette.Accent), paint(m.tr("You · Hello", "你 · 你好"), palette.Text), paint(m.tr("Assistant · Hello!", "助手 · 你好！"), palette.Muted), paint(m.tr("✓ Ready", "✓ 就绪"), palette.Success)} {
			sample = append(sample, "│"+fit(" "+s, sampleW-2)+"│")
		}
		sample = append(sample, "╰"+strings.Repeat("─", sampleW-2)+"╯")
		sample = frame.Gradient("popup", sample, sampleW, palette)
	}
	for i := 0; i < n; i++ {
		idx := p.top + i
		o := p.options[idx]
		s := "  " + o.label
		if idx == p.selected {
			s = bold("▸ "+o.label, t.Accent)
		}
		if o.current {
			s += " ✓"
		}
		if wide {
			s = clip(s, listW) + " │ "
			if i < len(sample) {
				s += sample[i]
			}
		}
		rows = append(rows, row(s))
	}
	if !wide {
		rows = append(rows, row(bold(m.tr("Preview", "预览"), palette.Accent)+"  "+paint(m.tr("✓ Ready", "✓ 就绪"), palette.Success)))
	}
	rows = append(rows, row(paint(p.help, t.Muted)), "╰"+strings.Repeat("─", bw-2)+"╯")
	g.h = len(rows)
	return frame.Gradient("popup", rows, bw, palette), g
}
