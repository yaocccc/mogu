// Package brand defines default visual presentation metadata for built-in
// backends and quota sources. Keeping brand-to-asset mappings inside
// internal/daemon/backend/ keeps daemon core, protocol, and clients generic.
package brand

import "github.com/yaocccc/mogu/internal/daemon/driver"

// Trusted symbolic Web SVG asset references. Clients map only these opaque
// tokens to locally bundled SVG artwork; they never infer brand identity from
// backend IDs, model names, labels, or Short text.
const (
	LogoPi          = "block-monogram"
	LogoOpenAI      = "hex-knot"
	LogoAntigravity = "rising-arch"
	LogoGemini      = "four-spark"
	LogoClaude      = "starburst"
)

// Default compact terminal glyphs (plain printable Unicode, width 1, no emoji
// variation selectors, no Nerd Fonts required).
const (
	ShortPi          = "π"
	ShortOpenAI      = "❯"
	ShortAntigravity = "△"
	ShortGemini      = "✦"
	ShortClaude      = "✳"
)

var (
	Pi          = driver.Identity{Short: ShortPi, Logo: LogoPi}
	OpenAI      = driver.Identity{Short: ShortOpenAI, Logo: LogoOpenAI}
	Antigravity = driver.Identity{Short: ShortAntigravity, Logo: LogoAntigravity}
	Gemini      = driver.Identity{Short: ShortGemini, Logo: LogoGemini}
	Claude      = driver.Identity{Short: ShortClaude, Logo: LogoClaude}
)
