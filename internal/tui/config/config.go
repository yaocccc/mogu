// Package config contains client-local presentation settings.
package config

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// Defaults captured from pi 1.5.0's KeybindingsManager, including pi-tui actions.
//
//go:embed defaults.json
var defaultJSON []byte

//go:embed pi.json
var themeJSON []byte

var modifiers = []string{"ctrl", "alt", "shift", "super", "meta", "hyper"}

var keyNames = map[string]string{
	"esc": "escape", "pgup": "pageup", "pgdown": "pagedown", "pgdn": "pagedown", " ": "space", "return": "enter",
}

func CanonicalKey(s string) string {
	s = strings.ToLower(s)
	var mods uint
	for {
		name, rest, ok := strings.Cut(s, "+")
		i := slices.Index(modifiers, name)
		if !ok || i < 0 {
			break
		}
		mods |= 1 << i
		s = rest
	}
	if key, ok := keyNames[s]; ok {
		s = key
	}
	var prefix string
	for i, m := range modifiers {
		if mods&(1<<i) != 0 {
			prefix += m + "+"
		}
	}
	return prefix + s
}

func KeyChord(k tea.KeyPressMsg) string {
	if k.Code == tea.KeyExtended {
		return ""
	}
	if k.Code >= 'A' && k.Code <= 'Z' {
		k.Code += 'a' - 'A'
		k.Mod |= tea.ModShift
	}
	return CanonicalKey(k.Keystroke())
}

// Matcher normalizes a chord once for all the actions checked on a keypress.
func (b Bindings) Matcher(chord string) func(string) bool {
	chord = CanonicalKey(chord)
	return func(action string) bool {
		return chord != "" && slices.Contains(b.bindings[action], chord)
	}
}

func (b Bindings) Match(action, chord string) bool { return b.Matcher(chord)(action) }
func (b Bindings) Keys(action string) []string     { return append([]string(nil), b.bindings[action]...) }
func (b Bindings) Actions() []string {
	a := slices.AppendSeq(make([]string, 0, len(b.bindings)), maps.Keys(b.bindings))
	slices.Sort(a)
	return a
}

func bindingValue(raw json.RawMessage) ([]string, error) {
	if strings.TrimSpace(string(raw)) == "null" {
		return nil, fmt.Errorf("binding must be a string or string array")
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{CanonicalKey(one)}, nil
	}
	var many []string
	if json.Unmarshal(raw, &many) != nil {
		return nil, fmt.Errorf("binding must be a string or string array")
	}
	for i := range many {
		many[i] = CanonicalKey(many[i])
	}
	return many, nil
}

func DefaultBindings() Bindings {
	var raw map[string]json.RawMessage
	_ = json.Unmarshal(defaultJSON, &raw)
	b := Bindings{bindings: map[string][]string{}}
	for k, v := range raw {
		b.bindings[k], _ = bindingValue(v)
	}
	windows := runtime.GOOS == "windows" || runtime.GOOS == "linux" && (os.Getenv("WSL_DISTRO_NAME") != "" || os.Getenv("WSL_INTEROP") != "")
	if windows {
		maps.Copy(b.bindings, map[string][]string{"app.model.cycleBackward": {"alt+p"}, "app.message.followUp": {"ctrl+q"}, "app.message.dequeue": {"alt+q"}, "app.clipboard.pasteImage": {"alt+v"}, "tui.editor.undo": {"alt+z"}, "tui.altScreen.search": {"ctrl+f"}})
	}
	if runtime.GOOS == "windows" {
		b.bindings["app.suspend"] = nil
		b.bindings["tui.editor.undo"] = []string{"ctrl+z"}
	}
	return b
}

func parseTheme(data []byte) (Theme, error) {
	var raw struct {
		Vars, Colors map[string]string
		Export       map[string]string
	}
	if e := json.Unmarshal(themeJSON, &raw); e != nil {
		return Theme{}, e
	}
	if e := json.Unmarshal(data, &raw); e != nil {
		return Theme{}, fmt.Errorf("pi theme: %w", e)
	}
	if raw.Vars == nil || raw.Colors == nil {
		return Theme{}, fmt.Errorf("pi theme: vars and colors must be objects")
	}
	resolve := func(s string) string {
		for range 32 {
			if v, ok := raw.Vars[s]; ok {
				s = v
			} else {
				break
			}
		}
		return s
	}
	get := func(k, fallback string) string {
		if s := raw.Colors[k]; s != "" {
			return resolve(s)
		}
		return resolve(fallback)
	}
	return Theme{Accent: get("accent", "#5fd7ff"), Border: get("border", "#4e4e4e"), Muted: get("muted", "#949494"), Dim: get("dim", "#666666"), Text: get("text", "#c0c0c0"), Background: resolve("bg"), UserBackground: get("userMessageBg", "#303030"), AssistantBackground: resolve("bg"), ToolBackground: get("toolPendingBg", "#1d1b24"), Success: get("success", "#87af00"), Error: get("error", "#d70000"), Warning: get("warning", "#d75f00"), Thinking: get("thinkingText", "#949494")}, nil
}
