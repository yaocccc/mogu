package tui

import (
	"cmp"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/tui/render"
)

type fastState struct {
	value    string
	levels   []string
	editable bool
}

func (m *Model) fastRow(t *tab) (fastState, bool) {
	r, _ := m.nextRoute(t)
	if r.RouteID == "" || len(r.Speeds) == 0 || len(r.Speeds) > 32 {
		return fastState{}, false
	}
	levels := append([]string{"auto"}, r.Speeds...)
	value := cmp.Or(m.preferredSpeed(r), "auto")
	return fastState{value: value, levels: levels, editable: r.Available && !t.sending}, true
}

func (m *Model) setNativeSpeed(t *tab, level string) tea.Cmd {
	r, _ := m.nextRoute(t)
	if !r.Available || t.sending || len(r.Speeds) == 0 || level != "auto" && !slices.Contains(r.Speeds, level) {
		return m.warn(m.tr("Speed unavailable for this model", "当前模型不支持该速度档位"))
	}
	if err := m.rememberSpeed(r, render.Variant(level == "auto", "", level)); err != nil {
		return m.warn(m.tr("Speed changed but could not be saved", "速度已更改，但偏好保存失败"))
	}
	return m.notice(m.tr("Next turns · ", "后续轮次 · ") + level)
}
