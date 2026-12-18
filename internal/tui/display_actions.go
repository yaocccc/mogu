package tui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/tui/render"
)

func (p *toolInspector) liveTimer() bool {
	return p.liveSecond != 0 || p.child.conversation() && (p.child.doc.LiveSecond != 0 || p.child.loaded && p.child.dirty)
}

// Targets are in pane rows, including any intro before a recording starts.
func (m *Model) displayTarget(x, y int) (render.Block, bool) {
	p := &m.inspector
	targets := p.targets
	flat := p.child != nil && p.child.flat
	if flat {
		targets = p.child.logTargets
	}
	if len(targets) == 0 || !m.inspectorContains(x, y) {
		return render.Block{}, false
	}
	// A replacement may have retired the last frame's template targets
	// between a mouse press and release, including while details load.
	if item, _, ok := m.inspectedTool(); !ok || p.needsDetails(&item) || item.Display == nil || item.Display.GenericDetail && !flat {
		return render.Block{}, false
	}
	left, width := m.inspectorContentBounds()
	top := m.inspectorBodyTop()
	if x < left || x >= left+width || y < top || y >= top+m.inspectorBodyHeight() {
		return render.Block{}, false
	}
	row := p.offset + y - top
	if i := blockAtOrBefore(targets, row); i >= 0 && row < targets[i].End {
		return targets[i], true
	}
	return render.Block{}, false
}

func (m *Model) tapDisplay(b render.Block) tea.Cmd {
	p := &m.inspector
	switch b.Role {
	case "displayRaw":
		p.raw, p.offset = !p.raw, 0
	case "displaySection":
		maputil.Put(&p.folds, b.ID, !b.Expanded)
		if w := p.child; w != nil && (w.flat || w.conversation()) {
			w.dirty, w.follow = true, false
		}
	case "subsession":
		if p.parent != nil {
			m.openNested(b) // introduction only, no nested recording request
			return nil
		}
		previous := *p
		cmd := m.openInspector(m.cur, b)
		m.inspector.parent = &previous
		return cmd
	}
	// Update schedules ticks before View has laid out newly revealed timers.
	p.liveSecond = -1
	p.cache = inspectorKey{}
	return nil
}
