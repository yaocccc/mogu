// Package extensionapi defines host-neutral UI contracts, not extension behavior.
package extensionapi

import "github.com/yaocccc/mogu/internal/tui/config"

type DetailHooks struct {
	Line       func(text, color string, width int) []string
	Clean      func(string) string
	CodeRows   func(source, path, language string, start, width int, theme config.Theme) []string
	DiffRows   func(diff string, width int, theme config.Theme) []string
	DiffCounts func(diff string) (added, removed int)
}

type Block struct {
	ID, Role string
	// InspectorParent/Task identify an isolated child view independently of
	// transcript positions or the mutable order of snapshot arrays.
	InspectorParent, InspectorTask string
	MessageIndex                   int
	Start, End                     int
	Foldable                       bool
	// Expanded is the effective state after global and per-ID overrides.
	// toolGroup ranges cover only their header; children have separate ranges.
	Expanded bool
}
