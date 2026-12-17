package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestReviewToolViewExample(t *testing.T) {
	dir := t.TempDir()
	example, err := os.ReadFile("../../examples/plugins/review.lua")
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "review.lua"), example, 0600))
	m := plugin.New(dir, nil)
	defer m.Close()
	var views atomic.Pointer[toolview.Registry]
	bindToolViews(m, &views)
	require.NoError(t, m.Reload([]string{"review"}))
	registry := views.Load()
	item := view.Item{Role: "tool", ToolName: "acme.review", Text: "One issue found.",
		Arguments: json.RawMessage(`{"target":"src/parser.go","focus":"Empty input"}`),
		Details:   json.RawMessage(`{"verdict":"changes_requested","findings":[{"severity":"error","location":"src/parser.go:12","message":"Check length before indexing."}]}`),
	}
	for _, driver := range []string{"pi", "codex"} {
		d := registry.Display(driver, item)
		require.That(t, d != nil && d.Plugin == "review" && len(d.Title) == 2 && d.Title[1].Text == "src/parser.go", d)
		require.That(t, len(d.Badge) == 1 && d.Badge[0].Tone == "warning" && len(d.Blocks) == 2 && len(d.Blocks[1].Rows) == 1, d)
		row := d.Blocks[1].Rows[0]
		require.That(t, len(row.Spans) == 3 && row.Spans[0].Tone == "danger" && len(row.Meta) == 1 && row.Meta[0].Text == "src/parser.go:12", row)
		require.That(t, len(d.Detail) == 4 && d.Detail[3].Text == item.Text, d)
	}
	plain := registry.Display("codex", view.Item{ToolName: "review", Text: "No issues."})
	require.That(t, plain != nil && len(plain.Blocks) == 1 && plain.Blocks[0].Text == "No issues.", plain)
}
