package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	write("review.lua", `return {id="review", description="Test", onLoad=function(m)
		m.tools.register{driver={"pi","codex"}, tool="review", card={title="Both"}}
		m.tools.usage{driver={"pi"}, tool="review", each="details.jobs", index=".slot", live={input=".count",output=".output",turns=".turns"}}
		m.tools.transcript{driver={"pi"}, tool="review", each="details.jobs", index=".slot", ref=".record", rpc="review.transcript"}
	end}`)
	write("alpha.lua", `return {id="alpha", description="Test", onLoad=function(m)
		local card={title="Original"}
		m.tools.register{driver={"pi"}, tool="review", card=card}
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
	// Winning the card doesn't override another plugin's independently registered projections.
	details := []byte(`{"jobs":[{"slot":7,"count":81}]}`)
	live, _ := old.Usage("pi", "review", "call", details)
	rpc, children := old.Children("pi", "review", details)
	require.That(t, len(live) == 1 && live[0].Input == 81 && rpc == "review.transcript" && len(children) == 1 && children[0].Index == 7, live, children)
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
	legacy := []string{
		`m.tools.view{driver={"pi"}, tool="other", card={title="old"}}`,
		`m.tools.register{driver={"pi"}, tool="other", card={title="X"}, detail={}}`,
		`m.tools.register{driver={"pi"}, tool="other", card={title="X"}, genericDetail=true}`,
		`m.tools.register{driver={"pi"}, tool="other", card={title="X"}, usage={}}`,
		`m.tools.register{driver={"pi"}, tool="other", card={title="X"}, subsession={}}`,
		`m.tools.register{driver={"pi"}, tool="other", card={blocks={{kind="list",each="details.jobs",row={open={subsession={ref=".ref"}}}}}}}`,
	}
	for _, bad := range append(legacy,
		`m.tools.usage{driver={"pi"}, tool="other", each="arguments.jobs", index=".id", live={input=".count",output=".output",turns=".turns"}}`,
		`m.tools.transcript{driver={"codex"}, tool="other", each="details.jobs", index=".id", ref=".ref", rpc="other.transcript"}`,
		`m.tools.transcript{driver={"pi"}, tool="other", each="details.jobs", index=".id", ref=".ref", rpc="other.command"}`,
		`m.tools.register{driver={"pi"}, tool="other", card={title={path="private.secret"}}}`,
		`m.tools.register{driver={"pi"}, tool="other", card={title="X"}, unknown=true}`,
		`m.tools.register{driver={"pi","codex"}, tool="other", card={title="X"}}; m.tools.register{driver={"codex"}, tool="other", card={title="Y"}}`,
	) {
		write("alpha.lua", `return {id="alpha", description="Test", onLoad=function(m) `+bad+` end}`)
		err := m.ReloadOne("alpha")
		require.That(t, err != nil && views.Load() == old, "failed reload replaced registry")
		if slices.Contains(legacy, bad) {
			require.That(t, strings.Contains(err.Error(), "tools.register") && strings.Contains(err.Error(), "tools.usage") && strings.Contains(err.Error(), "tools.transcript"), err)
		}
		info := proto.PluginInfo(list()[0])
		require.That(t, info.Active && info.LoadError == "setup" && slices.Equal(info.ToolViews, []string{"pi:review"}), info)
	}
	require.That(t, m.Reload(ids) != nil, "expected partial reload")
	check(views.Load(), "pi", "alpha", "Original")
	write("alpha.lua", `return {id="alpha", description="Test", onLoad=function(m)
		m.tools.register{driver={"pi"}, tool="review", card={title="Replacement"}}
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
	write("worker.lua", `return {id="worker", description="Test", onLoad=function(m)
		for _, tool in ipairs({"worker", "audit"}) do
			m.tools.register{driver={"pi"}, tool=tool, card={title=tool}}
			m.tools.usage{driver={"pi"}, tool=tool, each="details.jobs", index=".slot", live={input=".count",output=".output",turns=".turns"}}
			m.tools.transcript{driver={"pi"}, tool=tool, rpc="worker.transcript",
				each="details.jobs", index=".slot", ref=".record"}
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
