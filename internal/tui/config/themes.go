package config

import (
	"fmt"
	"math/rand/v2"
	"sync"
)

const DefaultThemeName = "gradient-classic"
const DefaultCardBackground = "#394042"

// Display order, legacy spelling and colors share one source of truth.
// Colors are accent, border, muted, dim, text, background, surface,
// success, error, warning. Classic uses Pi's original interactive palette.
var themes = [...]struct {
	name, alias, cardBackground string
	colors                      [10]string
}{
	{DefaultThemeName, "pi", DefaultCardBackground, [10]string{"#5fd7ff", "#4e4e4e", "#949494", "#767676", "#c0c0c0", "#262626", "#303030", "#87af00", "#d70000", "#d75f00"}},
	{"gradient-amber", "ayu-mirage", "#413b32", [10]string{"#ffcc66", "#535e73", "#b8c3d4", "#919dae", "#cccac2", "#1f2430", "#292f3c", "#bae67e", "#ff7373", "#ffd580"}},
	{"gradient-azure", "github", "#203858", [10]string{"#58a6ff", "#484f58", "#b1bac4", "#8b949e", "#e6edf3", "#0d1117", "#161b22", "#3fb950", "#f85149", "#d29922"}},
	{"gradient-clay", "claude", "#44332c", [10]string{"#e59978", "#645348", "#c5b6a8", "#97877c", "#f3e9df", "#211e1b", "#312a25", "#a8c693", "#ef958c", "#e6bf81"}},
	{"gradient-copper", "gruvbox", "#49382c", [10]string{"#fe8019", "#665c54", "#bdae93", "#a89984", "#ebdbb2", "#282828", "#3c3836", "#b8bb26", "#fb4934", "#fabd2f"}},
	{"gradient-frost", "nord", "#3c495b", [10]string{"#88c0d0", "#4c566a", "#a5b1c2", "#616e88", "#eceff4", "#2e3440", "#3b4252", "#a3be8c", "#bf616a", "#ebcb8b"}},
	{"gradient-indigo", "tokyo-night", "#2b3454", [10]string{"#7aa2f7", "#414868", "#a9b1d6", "#565f89", "#c0caf5", "#1a1b26", "#24283b", "#9ece6a", "#f7768e", "#e0af68"}},
	{"gradient-lavender", "catppuccin", "#3d3752", [10]string{"#cba6f7", "#585b70", "#a6adc8", "#6c7086", "#cdd6f4", "#1e1e2e", "#313244", "#a6e3a1", "#f38ba8", "#f9e2af"}},
	{"gradient-lilac", "rose-pine", "#38304a", [10]string{"#c4a7e7", "#524f67", "#908caa", "#6e6a86", "#e0def4", "#191724", "#26233a", "#9ccfd8", "#eb6f92", "#f6c177"}},
	{"gradient-mint", "codex", "#243e3d", [10]string{"#88e1cd", "#41535a", "#a8babc", "#819498", "#e9f1f0", "#13191c", "#20292d", "#77dba4", "#ff949f", "#ebc37c"}},
	{"gradient-moss", "everforest", "#3c493e", [10]string{"#a7c080", "#56635c", "#b8c5b2", "#9da9a0", "#d3c6aa", "#2d353b", "#343f44", "#a7c080", "#e67e80", "#dbbc7f"}},
	{"gradient-raspberry", "monokai", "#463039", [10]string{"#f92672", "#59594e", "#bcbcae", "#969686", "#f8f8f2", "#272822", "#383830", "#a6e22e", "#ff6188", "#e6db74"}},
	{"gradient-sand", "kanagawa", "#403a32", [10]string{"#c0a36e", "#54546d", "#b4b1a1", "#96969c", "#dcd7ba", "#1f1f28", "#2a2a37", "#98bb6c", "#e46876", "#e6c384"}},
	{"gradient-sky", "one-dark", "#314357", [10]string{"#61afef", "#4b5263", "#abb2bf", "#8892a3", "#d7dae0", "#282c34", "#323842", "#98c379", "#e06c75", "#e5c07b"}},
	{"gradient-teal", "solarized-dark", "#074550", [10]string{"#2aa198", "#586e75", "#93a1a1", "#839496", "#e0e7df", "#002b36", "#073642", "#92ae20", "#ff7771", "#d4a72c"}},
	{"gradient-violet", "dracula", "#413858", [10]string{"#bd93f9", "#555768", "#b6b7c8", "#9296ab", "#f8f8f2", "#282a36", "#343746", "#50fa7b", "#ff5555", "#f1fa8c"}},
	{"solid-amber", "flat-amber", "#433828", [10]string{"#edbc6c", "#635342", "#c4b8a6", "#a49786", "#eee2cc", "#24201b", "#342e26", "#adca88", "#ec9284", "#f3ca7d"}},
	{"solid-jade", "flat-jade", "#2b4138", [10]string{"#83c7a7", "#425b51", "#afc4b8", "#90a69a", "#defeeb", "#18231f", "#25322c", "#9adba0", "#ea9792", "#e1c477"}},
	{"solid-plum", "flat-plum", "#463348", [10]string{"#d5a4d9", "#645069", "#c8b4ca", "#aa93ad", "#f0e2ee", "#281f2a", "#382c3a", "#b4ce9e", "#f1a0ac", "#ecc382"}},
	{"solid-slate", "flat-slate", "#324052", [10]string{"#9bbfea", "#475264", "#b1bfce", "#8b9bad", "#e2e9f1", "#1b212a", "#282f39", "#93c6a3", "#ef9c9b", "#e1bf82"}},
}

func ThemeNames() []string {
	names := make([]string, len(themes))
	for i := range themes {
		names[i] = themes[i].name
	}
	return names
}

func CanonicalThemeName(name string) string {
	for i := range themes {
		if themes[i].alias == name {
			return themes[i].name
		}
	}
	return name
}

// Keep the startup draw stable across previews and configuration reloads.
var startupTheme = sync.OnceValue(func() string {
	names := ThemeNames()
	return names[rand.IntN(len(names))]
})

func LoadTheme(name string) (Theme, error) {
	name = CanonicalThemeName(name)
	if name == "random" {
		name = startupTheme()
	}
	for i := range themes {
		if themes[i].name != name {
			continue
		}
		p := &themes[i].colors
		t := Theme{
			FramePreset: name, Accent: p[0], Border: p[1], Muted: p[2], Dim: p[3], Text: p[4],
			Background: p[5], CardBackground: themes[i].cardBackground,
			UserBackground: p[6], AssistantBackground: p[5], ToolBackground: p[6],
			Success: p[7], Error: p[8], Warning: p[9], Thinking: p[2],
		}
		if name == DefaultThemeName {
			t.FramePreset, t.ToolBackground = "", "#1d1b24"
		}
		return t, nil
	}
	return Theme{}, fmt.Errorf("unknown theme %q", name)
}
