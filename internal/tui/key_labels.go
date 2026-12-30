package tui

import (
	"strings"
	"unicode/utf8"
)

var keyGlyphs = map[string]string{
	"enter": "⏎", "escape": "esc", "up": "↑", "down": "↓", "left": "←", "right": "→", "pageup": "pg↑", "pagedown": "pg↓",
}

// keyName formats one canonical binding for display only. Consume modifier prefixes,
// not every '+': the key itself may be '+' or an unfamiliar custom name.
func keyName(chord string) string {
	key, ctrl := strings.CutPrefix(chord, "ctrl+")
	var prefix string
	for {
		mod, rest, ok := strings.Cut(key, "+")
		if !ok || (mod != "alt" && mod != "shift" && mod != "super" && mod != "meta" && mod != "hyper") {
			break
		}
		prefix += mod + "+"
		key = rest
	}
	if ctrl {
		prefix += "^"
		if len(key) == 1 && key[0] >= 'a' && key[0] <= 'z' {
			key = strings.ToUpper(key)
		}
	}
	if glyph, ok := keyGlyphs[key]; ok {
		key = glyph
	} else if len(key) > 1 && key[0] == 'f' && strings.Trim(key[1:], "0123456789") == "" {
		key = strings.ToUpper(key)
	}
	return line(prefix + key)
}

// Text fields accept ordinary text even when it is bound to a menu action.
// Use the same rule to choose a shortcut for the hint and handle the key.
func fieldTextChord(chord string) bool {
	key := strings.TrimPrefix(chord, "shift+")
	return key == "space" || utf8.RuneCountInString(key) == 1
}

func (m *Model) fieldActionKey(fallback string, actions ...string) string {
	for _, action := range actions {
		for _, chord := range m.opts.Keys.Keys(action) {
			if chord != "" && !fieldTextChord(chord) {
				return keyName(chord)
			}
		}
	}
	return keyName(fallback)
}

// keyLabel shows the first effective key of an action.
func (m *Model) keyLabel(action string) string { return m.compactKey(action, "") }

// compactKey abbreviates a binding for the footer.
func (m *Model) compactKey(action, preferred string) string {
	key := m.opts.Keys.FirstKey(action, preferred)
	if key == "" {
		return "—"
	}
	return keyName(key)
}
