package tui

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestHeaderContextThresholds(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	tb := focusAstra(t, m, d)
	th := m.opts.Theme
	for _, tc := range []struct {
		tokens int
		label  string
		color  string
	}{
		{101700, " 10.2%", th.Dim},
		{500000, " 50.0%", th.Warning},
		{799999, " 80.0%", th.Warning},
		{800000, " 80.0%", th.Error},
	} {
		tb.snapshot.Meta.Stats.ContextTokens = &tc.tokens
		got := m.headerContext(tb)
		require.That(t, got == paint(tc.label, tc.color), tc.tokens, got)
	}
}
