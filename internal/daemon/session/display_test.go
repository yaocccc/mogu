package session

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestDisplayNamePrefersExplicitThenFirstUserInput(t *testing.T) {
	s := State{Items: []Item{{Role: "system", Text: "summary"}, {Role: "assistant", Text: "answer"}, {Role: "user", Text: "first input\ncontinued"}, {Role: "user", Text: "second input"}}}
	got := DisplayName(s)
	require.That(t, got == "first input\ncontinued", got)
	require.That(t, s.NativeName == "", "display fallback changed saved name")
	s.NativeName = "Explicit name"
	require.That(t, DisplayName(s) == s.NativeName, "explicit name must supersede preview")
	require.That(t, DisplayName(State{}) == "", "empty session must remain blank")
}
