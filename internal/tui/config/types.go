package config

import "github.com/yaocccc/mogu/internal/tui/i18n"

type Bindings struct {
	bindings map[string][]string
	editor   func() map[string]string
}

// MessageStylePane is the internal layout for recordings inside an inspector,
// not a selectable chat style. The pane supplies the padding and divider.
const MessageStylePane = "pane"

type Theme struct {
	// Language travels with the immutable presentation settings and their cache keys.
	Language i18n.Language `json:"-"`
	// MessageStyle is the client's chat style or MessageStylePane.
	// It never comes from a theme file.
	MessageStyle                                        string `json:"-"`
	FramePreset                                         string // Empty uses the classic border palette; comparable for transcript caching.
	Accent, Border, Muted, Dim, Text, Background        string
	CardBackground                                      string // Selected and hovered cards, also shared by message surfaces.
	UserBackground, AssistantBackground, ToolBackground string
	Success, Error, Warning, Thinking                   string
}
