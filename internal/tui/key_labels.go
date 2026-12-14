package tui

import "strings"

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
	switch key {
	case "enter":
		key = "⏎"
	case "escape":
		key = "esc"
	case "up":
		key = "↑"
	case "down":
		key = "↓"
	case "left":
		key = "←"
	case "right":
		key = "→"
	case "pageup":
		key = "pg↑"
	case "pagedown":
		key = "pg↓"
	default:
		if len(key) > 1 && key[0] == 'f' && strings.Trim(key[1:], "0123456789") == "" {
			key = strings.ToUpper(key)
		}
	}
	return line(prefix + key)
}

// keyLabel shows the first effective key of an action.
func (m *Model) keyLabel(action string) string { return m.compactKey(action, "") }

// compactKey abbreviates a binding for the footer (pi-goui input_footer.go).
func (m *Model) compactKey(action, preferred string) string {
	keys := m.opts.Keys.Keys(action)
	if len(keys) == 0 {
		return "—"
	}
	for _, key := range keys {
		if preferred != "" && key == preferred {
			return keyName(key)
		}
	}
	return keyName(keys[0])
}
