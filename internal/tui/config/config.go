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
	"sync"

	tea "charm.land/bubbletea/v2"
)

// Defaults captured from pi 1.5.0's KeybindingsManager, including pi-tui actions.
//
//go:embed defaults.json
var defaultJSON []byte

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

// FirstKey returns preferred if bound to action, otherwise the first effective
// binding, or "" when unbound, without allocating.
func (b Bindings) FirstKey(action, preferred string) string {
	keys := b.bindings[action]
	if len(keys) == 0 {
		return ""
	}
	if preferred != "" && slices.Contains(keys, preferred) {
		return preferred
	}
	return keys[0]
}
func (b Bindings) Actions() []string {
	return slices.Sorted(maps.Keys(b.bindings))
}

// EditorAction resolves a canonical chord. Modal fields reserve newlines
// for submission, while the composer accepts them.
func (b Bindings) EditorAction(chord string, multiline bool) string {
	if b.editor == nil || chord == "" {
		return ""
	}
	action := b.editor()[chord]
	if !multiline && action == "tui.input.newLine" {
		return ""
	}
	return action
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

// The embedded key lists are immutable. Overrides replace a whole list and
// Keys returns a copy, so only the action map is private to a client.
var defaults = sync.OnceValue(func() map[string][]string {
	var raw map[string]json.RawMessage
	_ = json.Unmarshal(defaultJSON, &raw)
	keys := make(map[string][]string, len(raw))
	for k, v := range raw {
		keys[k], _ = bindingValue(v)
	}
	return keys
})

func DefaultBindings() Bindings {
	b := Bindings{bindings: maps.Clone(defaults())}
	windows := runtime.GOOS == "windows" || runtime.GOOS == "linux" && (os.Getenv("WSL_DISTRO_NAME") != "" || os.Getenv("WSL_INTEROP") != "")
	if windows {
		maps.Copy(b.bindings, map[string][]string{"app.model.cycleBackward": {"alt+p"}, "app.clipboard.pasteImage": {"alt+v"}, "tui.editor.undo": {"alt+z"}, "tui.altScreen.search": {"ctrl+f"}})
	}
	if runtime.GOOS == "windows" {
		b.bindings["app.suspend"] = nil
		b.bindings["tui.editor.undo"] = []string{"ctrl+z"}
	}
	// Index after any client overrides. The first action in name order wins.
	b.editor = sync.OnceValue(func() map[string]string {
		out := map[string]string{}
		for _, a := range slices.Backward(b.Actions()) {
			if strings.HasPrefix(a, "tui.editor.") || a == "tui.input.newLine" {
				for _, chord := range b.bindings[a] {
					out[chord] = a
				}
			}
		}
		return out
	})
	return b
}
