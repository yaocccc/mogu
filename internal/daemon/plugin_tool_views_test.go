package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPluginToolViews(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	write := func(file, code string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", file), []byte(code), 0600))
	}
	write("review.lua", `return {id="review", setup=function(m)
		m.tools.view({driver={"pi","codex"}, tool="review", card={title="Both"}})
	end}`)
	write("alpha.lua", `return {id="alpha", setup=function(m)
		local card={title="Original"}
		m.tools.view({driver={"pi"}, tool="review", card=card})
		card.title="Changed"
	end}`)
	m := plugin.New(dir, nil)
	defer m.Close()
	var views atomic.Pointer[toolview.Registry]
	bindToolViews(m, &views)
	ids := []string{"review", "alpha"}
	require.NoError(t, m.Reload(ids))
	item := view.Item{Role: "tool", ToolName: "acme.review"}
	old := views.Load()
	check := func(r *toolview.Registry, driver, id, title string) {
		t.Helper()
		d := r.Display(driver, item)
		require.That(t, d != nil && d.Plugin == id && len(d.Title) == 1 && d.Title[0].Text == title, d)
	}
	check(old, "pi", "alpha", "Original")
	check(old, "codex", "review", "Both") // collision only applies to pi
	list := func() []plugin.Info {
		t.Helper()
		got, err := m.List(m.IDs())
		require.NoError(t, err)
		require.That(t, len(got) == 2, got)
		return got
	}
	entries := list()
	require.That(t, slices.Equal(entries[0].ToolViews, []string{"pi:review"}) && slices.Equal(entries[1].ToolViews, []string{"pi:review", "codex:review"}), entries)
	entries[0].ToolViews[0] = "changed"
	for _, bad := range []string{
		`m.tools.view({driver={"pi"}, tool="other", card={title={path="private.secret"}}})`,
		`m.tools.view({driver={"pi"}, tool="other", card={title="X"}, unknown=true})`,
		`m.tools.view({driver={"pi","codex"}, tool="other", card={title="X"}}); m.tools.view({driver={"codex"}, tool="other", card={title="Y"}})`,
	} {
		write("alpha.lua", `return {id="alpha",setup=function(m) `+bad+` end}`)
		require.That(t, m.ReloadOne("alpha") != nil && views.Load() == old, "failed reload replaced registry")
		info := proto.PluginInfo(list()[0])
		require.That(t, info.Active && info.LoadError == "setup" && slices.Equal(info.ToolViews, []string{"pi:review"}), info)
	}
	require.That(t, m.Reload(ids) != nil, "expected partial reload")
	check(views.Load(), "pi", "alpha", "Original")
	write("alpha.lua", `return {id="alpha",setup=function(m)
		m.tools.view({driver={"pi"}, tool="review", card={title="Replacement"}})
	end}`)
	require.NoError(t, m.ReloadOne("alpha"))
	check(views.Load(), "pi", "alpha", "Replacement")
	require.NoError(t, m.SetEnabled("alpha", false, func() error { return nil }))
	entries = list()
	require.That(t, len(entries[0].ToolViews) == 0 && !entries[0].Active, entries)
	check(old, "pi", "alpha", "Original")
	check(views.Load(), "pi", "review", "Both")
	check(views.Load(), "codex", "review", "Both")
	require.NoError(t, m.Reload(nil))
	require.That(t, views.Load() == nil, "stale declarations after disabling last view")
}

func TestPluginToolViewsConfigSwitch(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	write := func(file, code string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", file), []byte(code), 0600))
	}
	write("worker.lua", `return {id="worker", setup=function(m)
		local open={subsession={ref=".record", index=".slot"}}
		for _, tool in ipairs({"worker", "audit"}) do
			m.tools.view({driver={"pi"}, tool=tool, subsession={rpc="worker.transcript"},
				detail={{kind="list", each="details.jobs", row={open=open}}}})
		end
		m.command("ping", function() return "pong" end)
	end}`)
	m := plugin.New(dir, nil)
	defer m.Close()
	var views atomic.Pointer[toolview.Registry]
	bindToolViews(m, &views)
	ids := []string{"worker"}
	info := func() proto.PluginInfo {
		t.Helper()
		got, err := m.List(ids)
		require.NoError(t, err)
		require.That(t, len(got) == 1 && got[0].Active && got[0].LoadError == "", got)
		return proto.PluginInfo(got[0])
	}
	require.NoError(t, m.Reload(ids))
	got := info()
	require.That(t, views.Load().HasChildren("pi", "worker") && slices.Equal(got.ToolViewRPCs, []string{"worker.transcript"}) &&
		slices.Equal(got.ToolViews, []string{"pi:worker", "pi:audit"}), got)

	write("config.json", `{"worker":{"toolViews":false}}`)
	require.NoError(t, m.Reload(ids))
	got = info()
	require.That(t, views.Load() == nil && len(got.ToolViews) == 0 && len(got.ToolViewRPCs) == 0, got)
	_, err := m.Run(t.Context(), "worker.ping", "")
	require.NoError(t, err)
}
