package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
)

func TestReadAndGenericToolBoundedPreviews(t *testing.T) {
	for _, name := range []string{"read", "grep", "find", "ls", "mcp.example", "custom"} {
		t.Run(name, func(t *testing.T) {
			output := strings.Repeat("retained line\n", 20) + "HIDDEN_TAIL"
			item := visualItem(name, map[string]any{"path": "example.go", "offset": 7}, map[string]any{"debug": "HIDDEN_METADATA"}, output)
			for _, width := range []int{1, 2, 8, 20, 80} {
				rows := toolDetailRows(item, testTheme(), width)
				checkWidth(t, strings.Join(rows, "\n"), width)
				plain := ansi.Strip(strings.Join(rows, "\n"))
				require.That(t, !strings.Contains(plain, "HIDDEN_TAIL") && !strings.Contains(plain, "HIDDEN_METADATA"), "unbounded output or metadata shown")
				require.Thatf(t, len(rows) <= 11, "preview too tall: %d", len(rows))
				require.That(t, width != 80 || strings.Contains(plain, "… (truncated)"), "missing truncation marker")
				require.That(t, width != 80 || name != "read" || strings.Contains(plain, "7 │ retained line"), "lost saved line offset")
			}
			require.That(t, item.Text == output, "preview changed saved output")
		})
	}
}

func TestShortReadAndGenericCardsShrink(t *testing.T) {
	for _, name := range []string{"read", "ls", "mcp.example"} {
		item := visualItem(name, map[string]any{"path": "a.go"}, nil, "hello")
		rows := toolBody(item, testTheme(), Options{ExpandTools: true}, 120)
		if ansi.StringWidth(rows[1]) >= 40 {
			t.Fatalf("%s frame stretched: %s", name, ansi.Strip(rows[1]))
		}
		plain := ansi.Strip(strings.Join(rows, "\n"))
		for _, hidden := range []string{"Parameters", "Result", "Metadata", "Read preview"} {
			require.Thatf(t, !strings.Contains(plain, hidden), "unwanted heading %s", hidden)
		}
	}
}
