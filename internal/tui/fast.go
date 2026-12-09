package tui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
)

// Fastmode is the optional codex-fast extension's mode, shown like pi-goui's
// hostui Session.Picker: a "Fastmode" row in the model panel for
// openai-codex models, and a multiplier after the thinking level in the
// footer. The daemon owns the desired mode (fast.get, fast.set,
// fast.changed); a running session reports the mode its Pi actually uses in
// SessionMeta.Fast, empty when the extension is missing. An older daemon has
// none of this: the row simply never appears.

// codexFastLevels is pi-goui's hostui.CodexFastLevels.
var codexFastLevels = []string{"normal", "fast", "ultrafast"}

// codexMultiplier is presentation only (pi-goui cards.CodexMultiplier).
func codexMultiplier(mode string) string {
	switch mode {
	case "normal":
		return "x1"
	case "fast":
		return "x2.5"
	case "ultrafast":
		return "x8"
	}
	return ""
}

// codexModeLabel is pi-goui's cards.CodexModeLabel.
func codexModeLabel(mode string) string {
	if x := codexMultiplier(mode); x != "" {
		return mode + " " + x
	}
	return "normal x1"
}

// fastSuffix is the footer's multiplier; normal has none.
func fastSuffix(mode string) string {
	if mode == "normal" {
		return ""
	}
	return codexMultiplier(mode)
}

type fastState struct {
	value    string
	levels   []string
	editable bool
}

// fastRow is the Fastmode setting for the tab's shown model, if any.
func (m *Model) fastRow(t *tab) (fastState, bool) {
	model, _ := m.shownSettings(t)
	if model.Provider != "openai-codex" {
		return fastState{}, false
	}
	value, levels := m.fast.Level, m.fast.Levels
	if !t.offline() {
		// A running Pi reports its own mode; without the extension it has none.
		value = t.meta().Fast
		if !slices.Contains(levels, value) {
			levels = codexFastLevels
		}
	}
	if value == "" || len(levels) == 0 || len(levels) > 32 || !slices.Contains(levels, value) {
		return fastState{}, false
	}
	for _, l := range levels {
		if codexMultiplier(l) == "" {
			return fastState{}, false
		}
	}
	return fastState{value: value, levels: levels, editable: !m.fastSetting}, true
}

func (m *Model) requestFast() tea.Cmd {
	return m.call(request{method: proto.MethodFastGet}, nil)
}

// setFast asks the daemon to change the mode for every client; it starts no Pi.
func (m *Model) setFast(level string) tea.Cmd {
	if m.fastSetting {
		return nil
	}
	m.fastSetting = true
	return m.call(request{method: proto.MethodFastSet}, proto.FastSetParams{Level: level})
}

func (m *Model) fastReady(v proto.FastState) {
	m.fast = v
}

// fastFailed: fast.get failing (an older daemon) hides the row quietly.
func (m *Model) fastFailed(r request, e *proto.Error) {
	if r.method == proto.MethodFastGet {
		m.fast = proto.FastState{}
		return
	}
	m.fastSetting = false
	if e.Code == proto.CodeUnknownMethod {
		m.fast = proto.FastState{}
		m.warn(m.tr("The daemon does not support Fastmode", "daemon 不支持 Fastmode"))
		return
	}
	m.fail(m.tr("Fastmode failed (", "Fastmode 设置失败（") + e.Code + m.tr("): ", "）：") + e.Message)
}
