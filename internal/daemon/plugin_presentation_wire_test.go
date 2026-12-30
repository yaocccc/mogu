//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPluginPresentationOverWire(t *testing.T) {
	f := extensionFixture(t, "ui", []byte(`return {id="ui", description="Test", onLoad=function(m)
		m.command("show",function(c)
			c:open({kind="modal",title="Summary",blocks={{kind="tabs",tabs={{key="one",title="Tab",
				blocks={{kind="heading",markdown="**Status**"},{kind="meter",label="Load",percent=50,tone="muted",resetAt=12345},
					{kind="text",text="Launch",tone="accent"},
					{kind="list",rows={
						{key="1",spans={{text="Task",underline=true}},checked=false},
						{text="Item",checked=true,blocks={{kind="text",spans={{text="X",code=true},{text="Y",strike=true}}}}},
					}}}
			}}}}})
		end)
	end}`))
	w := f.connect(t)
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, info.QuotaFooter == nil && slices.Equal(info.PluginCommands, []string{"ui.show"}), info)
	w.fails(proto.CodeUnknownMethod, "plugins.act", map[string]string{"cardId": "ui.item", "actionId": "1"})
	open := callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, proto.PluginRunParams{Name: "ui.show"}).Open
	require.That(t, open != nil && open.Container == "modal" && open.Title == "Summary" && len(open.Blocks) == 1 && len(open.Blocks[0].Tabs) == 1, open)
	tab := open.Blocks[0].Tabs[0]
	require.That(t, len(tab.Blocks) == 4 && tab.Blocks[0].Spans[0].Text == "Status" && tab.Blocks[0].Spans[0].Bold &&
		tab.Blocks[1].Label == "Load" && tab.Blocks[1].Tone == "muted" && tab.Blocks[1].Percent != nil && *tab.Blocks[1].Percent == 50 && tab.Blocks[1].ResetAt == 12345 &&
		tab.Blocks[2].Kind == "text" && tab.Blocks[2].Tone == "accent", tab)
	// Styled literals travel as spans, not two competing copies of the text.
	require.That(t, tab.Blocks[2].Text == "" && slices.Equal(tab.Blocks[2].Spans,
		[]view.PluginSpan{{Text: "Launch", Tone: "accent"}}), tab.Blocks[2])
	rows := tab.Blocks[3].Rows
	require.That(t, len(rows) == 2 && rows[0].Checked != nil && !*rows[0].Checked && rows[0].Key == "1" &&
		rows[0].Spans[0].Text == "Task" && rows[0].Spans[0].Underline && rows[0].Action == nil &&
		rows[1].Checked != nil && *rows[1].Checked && rows[1].Action == nil, rows)
	block := rows[1].Blocks[0]
	require.That(t, slices.Equal(block.Spans, []view.PluginSpan{{Text: "X", Code: true}, {Text: "Y", Strike: true}}), block)
}

func TestPluginRemovedAPIsRejectedOverWire(t *testing.T) {
	dir := pluginWireDir(t)
	pluginsDir := filepath.Join(dir, "plugins")
	require.NoError(t, os.Mkdir(pluginsDir, 0700))
	cases := map[string]string{
		"sidebar":    `return {id="sidebar", description="Test", onLoad=function(m) m.sidebar.register("x", {title="X", render=function() return {} end}) end}`,
		"action":     `return {id="action", description="Test", onLoad=function(m) m.action("x", function() end) end}`,
		"legacySnap": `return {id="legacySnap", description="Test", onLoad=function(m) m.command("x", function() end, {snapshot=true}) end}`,
	}
	for id, src := range cases {
		require.NoError(t, os.WriteFile(filepath.Join(pluginsDir, id+".lua"), []byte(src), 0600))
	}
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir = dir })
	w := f.connect(t)
	for id := range cases {
		w.fails(proto.CodeBackend, proto.MethodPluginsSetEnabled, proto.PluginSetEnabledParams{ID: id, Enabled: true})
	}
	list := callResult[proto.PluginList](w, proto.MethodPluginsList, nil)
	require.That(t, len(list.Plugins) == len(cases), list)
	for _, p := range list.Plugins {
		require.That(t, !p.Enabled && !p.Active, p)
	}
}
