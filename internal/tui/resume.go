package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
)

func (m *Model) resumeRow(o option, width int, cursor bool) string {
	th := m.opts.Theme
	label := line(o.label)
	if o.disabled {
		return "  " + paint(clip(label, width-2), th.Muted)
	}

	// The cursor follows navigation; the check stays on the viewed session.
	tail := ""
	if width >= 10 {
		tail = render.Variant(o.current, paint(" ✓", th.Accent), "  ") + "  "
	}
	space := width - 2 - ansi.StringWidth(tail)
	// Keep six title cells before showing a complete timestamp.
	if o.meta != "" && space >= 6+2+ansi.StringWidth(o.meta) {
		tail = "  " + paint(o.meta, th.Muted) + tail
		space -= 2 + ansi.StringWidth(o.meta)
	}
	text := ansi.Truncate(label, space, "…")
	title := paint(text, th.Text)
	if left := space - ansi.StringWidth(text) - 2; left >= 3 && o.detail != "" {
		title += "  " + paint(ansi.Truncate(line(o.detail), left, "…"), th.Muted)
	}
	content := fit(title, space) + tail
	if cursor {
		return render.ActiveSessionRow(content, width, th)
	}
	return "  " + content
}

const resumeGap = "   "

func (m *Model) resumeActions(p *popup) (enter, action, remove string) {
	remove = m.tr("^D delete", "^D 删除")
	if p.hidden {
		return m.tr("⏎ restore+open", "⏎ 恢复并打开"), m.tr("^R restore", "^R 恢复"), remove
	}
	return m.tr("⏎ open", "⏎ 打开"), m.tr("^R rename", "^R 重命名"), remove
}

func (m *Model) resumeHint(p *popup) string {
	enter, action, remove := m.resumeActions(p)
	keys := []string{enter, m.tr("tab scope", "tab 范围"), action, remove, m.tr("esc close", "esc 关闭")}
	if p.nextPage != "" {
		keys = append(keys, m.tr("^L more", "^L 更多"))
	}
	return strings.Join(keys, resumeGap)
}

// All scopes use the same shortcuts row. Fit it before measuring the clickable
// archive actions so the text and hit areas also agree on narrow screens.
func (m *Model) resumeHelp(p *popup, g *popupGeom, width, y int) string {
	enter, action, remove := m.resumeActions(p)
	prefix := ""
	available := width
	if len(p.resumePages) != 0 {
		n := len(p.options)
		if n == 1 && p.options[0].disabled {
			n = 0
		}
		prefix = fmt.Sprintf("%d/%d  ", n, p.resumeTotal)
		for _, page := range p.resumePages {
			if page.pending {
				if strings.TrimSpace(p.edit.Value()) == "" {
					prefix += m.tr("Loading titles…  ", "加载标题中…  ")
				} else {
					prefix += m.tr("Searching…  ", "搜索中…  ")
				}
				break
			}
		}
		width -= ansi.StringWidth(prefix)
	}
	text := p.help
	if ansi.StringWidth(text) > width {
		more := ""
		if p.nextPage != "" {
			more = "  ^L"
		}
		text = enter + "  tab  " + action + "  " + remove + "  esc" + more
		if ansi.StringWidth(text) > width {
			text = action + resumeGap + remove + more
		}
		if ansi.StringWidth(text) > width {
			action, remove = "^R", "^D"
			text = action + resumeGap + remove + more
		}
	}
	text = clip(prefix+text, available)
	if g.archiveSelection != nil {
		hit := func(label string) hitRect {
			before, _, found := strings.Cut(text, label)
			if !found {
				return hitRect{}
			}
			return hitRect{2 + ansi.StringWidth(before), y, ansi.StringWidth(label)}
		}
		g.restore, g.remove = hit(action), hit(remove)
	}
	return text
}
