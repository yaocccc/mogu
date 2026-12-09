package config

import "github.com/yaocccc/mogu/internal/tui/i18n"

type Bindings struct{ bindings map[string][]string }
type Theme struct {
	// Language travels with the immutable presentation settings and their cache keys.
	Language                                            i18n.Language `json:"-"`
	FramePreset                                         string        // Empty uses the pi border palette; comparable for transcript caching.
	Accent, Border, Muted, Dim, Text, Background        string
	UserBackground, AssistantBackground, ToolBackground string
	Success, Error, Warning, Thinking                   string
}
