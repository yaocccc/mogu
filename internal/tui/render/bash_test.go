package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
)

func TestBashCompactCard(t *testing.T) {
	command := "git -C .worker-question-demo status --short"
	item := visualItem("bash", map[string]any{"command": command, "timeout": 10}, nil, "")
	for _, width := range []int{80, 160} {
		rows := toolBody(item, testTheme(), Options{ExpandTools: true}, width)
		plain := ansi.Strip(strings.Join(rows, "\n"))
		for _, want := range []string{command + " (Timeout: 10)", "(no output)"} {
			require.Thatf(t, strings.Contains(plain, want), "missing %q: %s", want, plain)
		}
		for _, bad := range []string{"1 │", "Parameters", "Result"} {
			require.Thatf(t, !strings.Contains(plain, bad), "unwanted %q: %s", bad, plain)
		}
		require.That(t, ansi.StringWidth(rows[1]) == ansi.StringWidth(command+" (Timeout: 10)")+4, "bash frame did not shrink to command width")
	}
	detail := bashDetailRows(item, testTheme(), 100)
	require.That(t, strings.Contains(detail[0], paint("(Timeout: 10)", visualDim(testTheme()))), "parameters are not dim-colored on the command row")
	for _, width := range []int{1, 8, 20, 40} {
		checkWidth(t, strings.Join(bashDetailRows(item, testTheme(), width), "\n"), width)
	}
	item = visualItem("bash", map[string]any{"command": "pwd"}, nil, "")
	plain := ansi.Strip(strings.Join(bashDetailRows(item, testTheme(), 80), "\n"))
	require.That(t, plain == "pwd\n\n(no output)", plain)
}

func TestBashOutputHeadLimit(t *testing.T) {
	for _, output := range []string{strings.Repeat("line\n", 20) + "HIDDEN_TAIL", strings.Repeat("界", 300) + "HIDDEN_TAIL"} {
		item := visualItem("bash", map[string]any{"command": "echo test"}, nil, output)
		rows := bashDetailRows(item, testTheme(), 30)
		plain := ansi.Strip(strings.Join(rows, "\n"))
		require.That(t, !strings.Contains(plain, "HIDDEN_TAIL") && strings.Contains(plain, "… (truncated)"), plain)
		require.Thatf(t, len(rows) <= 2+bashOutputRows+1, "too many output rows: %d", len(rows))
		require.That(t, item.Text == output, "saved output was changed")
	}
	item := visualItem("bash", map[string]any{"command": "echo test"}, nil, strings.Repeat("line\n", bashOutputRows))
	require.That(t, !strings.Contains(strings.Join(bashDetailRows(item, testTheme(), 30), "\n"), "truncated"), "exactly eight lines marked truncated")
	for _, width := range []int{1, 2, 4, 8, 20, 40} {
		checkWidth(t, strings.Join(toolBody(item, testTheme(), Options{ExpandTools: true}, width), "\n"), width)
	}
}
