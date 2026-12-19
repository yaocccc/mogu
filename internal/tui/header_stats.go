package tui

import (
	"cmp"

	"github.com/yaocccc/mogu/internal/tui/render"
)

func (m *Model) headerContext(t *tab) string {
	th := m.opts.Theme
	dim := cmp.Or(th.Dim, th.Muted)
	percent, label, _ := render.ContextParts(t.meta())
	color := dim
	switch {
	case percent >= 80:
		color = th.Error
	case percent >= 50:
		color = th.Warning
	}
	label = cmp.Or(label, m.tr("Context", "上下文"))
	return paint(" "+label, color)
}
