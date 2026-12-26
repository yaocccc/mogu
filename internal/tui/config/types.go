package config

import "github.com/yaocccc/mogu/internal/tui/i18n"

type Bindings struct {
	bindings map[string][]string
	editor   func() map[string]string
}

type Theme struct {
	// Language travels with the immutable presentation settings and their cache keys.
	Language i18n.Language `json:"-"`
	// MessageStyle is the client's chat style. It never comes from a theme file.
	MessageStyle                                 string `json:"-"`
	FramePreset                                  string // Empty uses the classic border palette; comparable for transcript caching.
	Accent, Border, Muted, Dim, Text, Background string
	CardBackground                               string // Selected and hovered cards, also shared by message surfaces.
	Success, Error, Warning, Thinking            string
}
