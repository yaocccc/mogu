package config

import (
	tea "charm.land/bubbletea/v2"
	"testing"
)

func TestKeyChord(t *testing.T) {
	for _, tc := range []struct {
		k    tea.KeyPressMsg
		want string
	}{
		{tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl | tea.ModShift}, "ctrl+shift+p"},
		{tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift}, "shift+enter"},
		{tea.KeyPressMsg{Code: '-', Mod: tea.ModCtrl}, "ctrl+-"},
		{tea.KeyPressMsg{Code: 'L', Text: "L"}, "shift+l"},
		{tea.KeyPressMsg{Code: 'l', Text: "L", Mod: tea.ModShift}, "shift+l"},
		{tea.KeyPressMsg{Code: tea.KeyPgDown}, "pagedown"},
		{tea.KeyPressMsg{Code: tea.KeyEscape}, "escape"},
		{tea.KeyPressMsg{Code: tea.KeyExtended, Text: "ctrl+c"}, ""},
	} {
		if got := KeyChord(tc.k); got != tc.want {
			t.Errorf("%+v: %q != %q", tc.k, got, tc.want)
		}
	}
}
