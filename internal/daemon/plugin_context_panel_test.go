package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPluginPanelContextLimits(t *testing.T) {
	// Exercise both encoders: Lua receives unescaped descriptions, but the
	// final wire panel pays for every HTML escape, including repeated spans.
	h, read := pluginContextFixture(t)
	description := strings.Repeat("<>&", 171)[:512]
	var defs []driver.ContextTool
	for i := range 64 {
		name := fmt.Sprintf("%s%02d", strings.Repeat("a.", 63), i)
		defs = append(defs, driver.ContextTool{Name: name, Description: description})
	}
	encoded, err := json.Marshal(defs)
	require.NoError(t, err)
	require.NoError(t, h.state.LoadEntries([]byte(`{"entries":[{"id":"s","type":"message","message":{"role":"system","toolsAdded":`+string(encoded)+`}}]}`)))
	h.snapshot.Items = nil
	for i := range 65 {
		name := fmt.Sprintf("%s%02d", strings.Repeat("b.", 47), i)
		h.snapshot.Items = append(h.snapshot.Items, view.Item{Role: "tool", ToolName: name, EstimatedTokens: 12345})
	}
	raw := read(plugin.SnapshotContext, "", nil)
	dir := t.TempDir()
	script, err := os.ReadFile("../../examples/plugins/context.lua")
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "context.lua"), script, 0600))
	m := plugin.New(dir, nil)
	t.Cleanup(m.Close)
	require.NoError(t, m.Reload([]string{"context"}))
	result, err := m.RunWithSnapshot(t.Context(), "context.context", "", func(_ context.Context, _ string, source plugin.SnapshotSource) (json.RawMessage, string) {
		require.That(t, source == plugin.SnapshotContext)
		return raw, ""
	})
	require.NoError(t, err)
	panel, err := decodePanel(string(result.Panel))
	require.NoError(t, err)
	items := panel.Tabs[1].Items
	require.That(t, len(items) == 129 && items[128].Title == "Unnamed / grouped", len(items))
	for i, def := range defs {
		desc := items[i].Detail[0]
		require.That(t, items[i].Title == def.Name && desc.Text == description && desc.Spans == nil, i)
	}
}
