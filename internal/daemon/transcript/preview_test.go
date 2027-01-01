package transcript

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestTranscriptPrefixBoundary(t *testing.T) {
	for limit, want := range []string{"…", "a…", "a…", "a…", "a界…", "a界…", "a界…", "a界…", "a界🙂"} {
		require.That(t, Prefix("a界🙂", limit) == want, limit)
	}
}

func TestDeferredPreview(t *testing.T) {
	padding := strings.Repeat("x", 1020)
	osc := "\x1b]0;" + strings.Repeat("hidden", 200) + "\a"
	for _, tc := range []struct{ role, source, want string }{
		{"user", osc + padding + "界", padding + "…"},
		{"assistant", "界" + padding + osc, "…" + padding},
		{"tool", "工具" + padding, "…" + padding},
		{"toolResult", "\x1b[31m<&>\n\x1b[0m", "<&>\n"},
		{"thinking", "private", ""},
		{"user", "\u009dhidden\u009cvisible", ""},
	} {
		v := view.Item{Role: tc.role, DeferredBytes: 5000}
		base := len(mustJSON(t, v))
		v.Text = tc.want
		cost := len(mustJSON(t, v)) - base
		text, n := DeferredPreview(tc.role, tc.source, 4096)
		require.That(t, text == tc.want && n == cost, tc.role)
		if cost > 0 {
			text, n = DeferredPreview(tc.role, tc.source, cost-1)
			require.That(t, text == "" && n == 0, "partially filled preview", tc.role)
		}
	}
}

func TestTruncatedOutput(t *testing.T) {
	const marker = "\n[output truncated]"
	prefix := strings.Repeat("x", 1023)
	require.That(t, TruncatedOutput("\x1b[31m"+prefix+"界rest") == prefix+"…"+marker)
	require.That(t, TruncatedOutput("\u009dhidden\u009cvisible") == marker)
}
