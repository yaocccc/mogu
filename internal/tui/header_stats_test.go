package tui

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestHeaderContextThresholds(t *testing.T) {
	m, d := wideFixture(t)
	tb := focusAstra(t, m, d)
	th := m.opts.Theme
	for _, tc := range []struct {
		tokens int
		label  string
		detail string
		color  string
	}{
		{101700, " 10.2%", "101.7K/1M", th.Dim},
		{500000, " 50.0%", "500K/1M", th.Warning},
		{799999, " 80.0%", "800K/1M", th.Warning},
		{800000, " 80.0%", "800K/1M", th.Error},
	} {
		tb.snapshot.Meta.Stats.ContextTokens = &tc.tokens
		compact, detail := m.headerContext(tb)
		require.That(t, compact == paint(tc.label, tc.color) && detail == paint(tc.detail, th.Dim), tc.tokens, compact, detail)
	}
}
