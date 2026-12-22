package tui

import (
	"cmp"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// Shared speed multipliers are presentation-only; the route supplies the levels.
var speedMultipliers = map[string]string{"normal": "x1", "fast": "x2.5", "ultrafast": "x8"}

func speedMultiplier(mode string) string { return speedMultipliers[mode] }

func speedLabel(mode string) string {
	if x := speedMultiplier(mode); x != "" {
		return mode + " " + x
	}
	return "normal x1"
}

// fastSuffix is the footer's multiplier; normal has none.
func fastSuffix(mode string) string {
	if mode == "normal" {
		return ""
	}
	return speedMultiplier(mode)
}

type fastState struct {
	native   bool
	value    string
	levels   []string
	editable bool
}

// Only the selected route grants tiers. Shared preferences belong to an
// instance; local overrides belong to a route and apply to next turns only.
func (m *Model) fastRow(t *tab) (fastState, bool) {
	r, _ := m.selectedRoute(t)
	if r.RouteID == "" || len(r.Speeds) == 0 || len(r.Speeds) > 32 {
		return fastState{}, false
	}
	if !r.SharedSpeed {
		levels := append([]string{"auto"}, r.Speeds...)
		value := cmp.Or(m.preferredSpeed(r), "auto")
		return fastState{native: true, value: value, levels: levels, editable: r.Available && !t.sending}, true
	}
	if r.BackendID == "" {
		return fastState{}, false
	}
	value := m.speeds[r.BackendID].Level
	meta := t.meta()
	if !t.offline() && meta.Phase == proto.PhaseLive {
		owner := meta.Source
		if active, ok := routeByID(m.routeRows(t), meta.ActiveRoute); ok {
			owner = active.BackendID
		}
		if owner == r.BackendID {
			// A live writer's actual level (even absent) supersedes its default.
			value = meta.Speed
		}
	}
	if value == "" || !slices.Contains(r.Speeds, value) {
		return fastState{}, false
	}
	return fastState{value: value, levels: r.Speeds, editable: r.Available && !m.speedSetting[r.BackendID]}, true
}

func (m *Model) requestSpeeds() tea.Cmd {
	return m.call(request{method: proto.MethodSpeedList}, nil)
}

func (m *Model) setNativeSpeed(t *tab, level string) tea.Cmd {
	r, _ := m.selectedRoute(t)
	if r.SharedSpeed || !r.Available || t.sending || len(r.Speeds) == 0 || level != "auto" && !slices.Contains(r.Speeds, level) {
		return m.warn(m.tr("Speed unavailable for this model", "当前模型不支持该速度档位"))
	}
	if err := m.rememberSpeed(r, render.Variant(level == "auto", "", level)); err != nil {
		return m.warn(m.tr("Speed changed but could not be saved", "速度已更改，但偏好保存失败"))
	}
	return m.notice(m.tr("Next turns · ", "后续轮次 · ") + level)
}

func (m *Model) setSharedSpeed(t *tab, level string) tea.Cmd {
	r, _ := m.selectedRoute(t)
	if m.conn == nil || !r.SharedSpeed || !r.Available || r.BackendID == "" || m.speedSetting[r.BackendID] || !slices.Contains(r.Speeds, level) {
		return nil
	}
	if m.speedSetting == nil {
		m.speedSetting = make(map[string]bool)
	}
	m.speedSetting[r.BackendID] = true
	return m.call(request{method: proto.MethodSpeedSet, speedBackend: r.BackendID}, proto.SpeedSetParams{BackendID: r.BackendID, Level: level})
}

// List and set replies may arrive after a newer change on this connection.
func (m *Model) speedReady(v proto.SpeedState) {
	if v.BackendID == "" {
		return
	}
	if prev, ok := m.speeds[v.BackendID]; ok && prev.Revision >= v.Revision {
		return
	}
	if m.speeds == nil {
		m.speeds = make(map[string]proto.SpeedState)
	}
	m.speeds[v.BackendID] = v
}
