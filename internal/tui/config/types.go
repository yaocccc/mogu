package config

import "github.com/yaocccc/mogu/internal/tui/i18n"

type Bindings struct {
	bindings map[string][]string
	editor   func() map[string]string
}
type Theme struct {
	// Language travels with the immutable presentation settings and their cache keys.
	Language i18n.Language `json:"-"`
	// MessageStyle is style1, style2 or style3 (MessageStyle*); empty renders
	// as style1. Clients set it from tui.json, never from a theme file.
	MessageStyle                                        string `json:"-"`
	FramePreset                                         string // Empty uses the pi border palette; comparable for transcript caching.
	Accent, Border, Muted, Dim, Text, Background        string
	UserBackground, AssistantBackground, ToolBackground string
	Success, Error, Warning, Thinking                   string
}
