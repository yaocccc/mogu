//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func summaryFakeFixture(t *testing.T, script string) (fixture, *wire, *drivertest.Fake, proto.SessionMeta) {
	t.Helper()
	fk := drivertest.New(drivertest.Config{
		Kind:      "codex",
		Namespace: "summary",
		Models:    []driver.Model{{Provider: "p", ID: "m"}},
	})
	reg, err := driver.NewRegistry(driver.Instance{ID: "cx", Kind: "codex", Driver: fk, Health: driver.Ready})
	require.NoError(t, err)
	f := newWireDaemon(t, func(c *daemon.Config) {
		c.Backends = reg
		if script != "" {
			c.Plugins = []string{"demo"}
			dir := filepath.Join(c.StateDir, "plugins")
			require.NoError(t, os.MkdirAll(dir, 0700))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "demo.lua"), []byte(`return {id="demo",description="Test",onLoad=function(m)
`+script+`
end}`), 0600))
			writeJSON(t, filepath.Join(c.StateDir, proto.DaemonConfigFile), map[string][]string{"plugins": c.Plugins})
		}
	})
	fk.Seed("cold-cx", f.root, "u1", []driver.Record{{ID: "u1", Role: "user", Text: "seed prompt"}})
	w := f.connect(t)
	var logicalID string
	waitFor(t, 3*time.Second, "discovered summary session", func() bool {
		list := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Refresh: true})
		if len(list.Sessions) == 1 {
			logicalID = list.Sessions[0].LogicalID
			return true
		}
		return false
	})
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logicalID})
	meta := w.snapshot(opened.Session.Session).Meta
	return f, w, fk, meta
}

func summaryFixture(t *testing.T, script string) edgeFixture {
	t.Helper()
	return edgeBackendFixture(t, func(c *daemon.Config) {
		c.Plugins = []string{"demo"}
		dir := filepath.Join(c.StateDir, "plugins")
		require.NoError(t, os.MkdirAll(dir, 0700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "demo.lua"), []byte(`return {id="demo",description="Test",onLoad=function(m)
`+script+`
end}`), 0600))
		writeJSON(t, filepath.Join(c.StateDir, proto.DaemonConfigFile), map[string][]string{"plugins": c.Plugins})
	})
}

func TestSessionSummaryWire(t *testing.T) {
	t.Parallel()
	f, w, fk, m := summaryFakeFixture(t, `
		local suffix=""
		m.command("save",function() suffix="!" end)
		m.summary.register("z",{title="State",render=function(c)
			return {{kind="text",text=c.logicalId..suffix}}
		end})
		m.summary.register("a",{title="Stats",render=function(c)
			local s=c.session
			assert(not s.recorded and not s.items and not s.file)
			return {{kind="text",text=s.driver..":"..s.phase..":"..s.groups.user.count}}
		end})
		m.summary.register("bad",{title="Invalid",render=function()
			return {{kind="button",label="Run",on={click={command="save"}}}}
		end})`)
	snap := w.snapshot(m.Session)
	q := proto.SessionSummaryParams{Session: m.Session, BindingEpoch: &m.BindingEpoch}
	read := func() proto.SessionSummaryResult {
		return callResult[proto.SessionSummaryResult](w, proto.MethodSessionSummary, q)
	}
	other := f.connect(t)
	other.fails(proto.CodeNotFound, proto.MethodSessionSummary, q)
	got := read()
	require.That(t, got.Revision == snap.Revision && len(got.Cards) == 2, got)
	a, z := got.Cards[0], got.Cards[1]
	require.That(t, a.ID == "demo.a" && a.Title == "Stats" && len(a.Blocks) == 1 && a.Blocks[0].Text == "codex:cold:1" && z.ID == "demo.z" && z.Text == m.LogicalID, got)
	require.That(t, fk.Counts().Opened == 0 && fk.Counts().NativeSends == 0, fk.Counts())
	w.call(proto.MethodPluginsRun, proto.PluginRunParams{Name: "demo.save"}, nil)
	raw := readWireEvent[json.RawMessage](other, proto.EventPluginsSummaryChanged)
	require.That(t, string(raw) == "{}" && !hasEvent(other.events, proto.EventPluginSidebarChanged), other.events)
	got = read()
	require.That(t, len(got.Cards) == 2 && got.Cards[1].Text == m.LogicalID+"!", got)
	dash := callResult[view.Dashboard](other, proto.MethodDashboardSubscribe, proto.DashboardSubscribeParams{Passive: true})
	require.That(t, len(dash.PluginCards) == 0, dash.PluginCards)
}

func TestSessionSummaryRefreshWire(t *testing.T) {
	t.Parallel()
	f, w, _, m := summaryFakeFixture(t, `m.summary.register("state",{title="State",emptyText="No jobs",countRows=true,render=function() return {} end})`)
	other := f.connect(t)
	info := callResult[proto.DaemonInfo](other, proto.MethodDaemonInfo, nil)
	want := proto.PluginWidget{Kind: "summary", ID: "demo.state", Title: "State", EmptyText: "No jobs", CountRows: true}
	require.That(t, len(info.PluginWidgets) == 1 && info.PluginWidgets[0] == want && len(info.PluginSidebar) == 0, info.PluginWidgets)
	q := proto.SessionSummaryParams{Session: m.Session, BindingEpoch: &m.BindingEpoch}
	got := callResult[proto.SessionSummaryResult](w, proto.MethodSessionSummary, q)
	require.That(t, got.Cards != nil && len(got.Cards) == 0, got)
	for _, enabled := range []bool{false, true} {
		w.call(proto.MethodPluginsSetEnabled, proto.PluginSetEnabledParams{ID: "demo", Enabled: enabled}, nil)
		changed := readWireEvent[proto.PluginsChanged](other, proto.EventPluginsChanged)
		if enabled {
			require.That(t, len(changed.Widgets) == 1 && changed.Widgets[0] == want, changed)
		} else {
			require.That(t, changed.Widgets != nil && len(changed.Widgets) == 0, changed)
		}
	}
}

func TestSessionSummarySourceWire(t *testing.T) {
	t.Setenv("MOGU_TEST_CONTEXT", "1")
	e := summaryFixture(t, `
		local function source(driver)
			return {driver={driver}, tool="grep", card={blocks={{kind="line",spans={path="arguments.pattern"}}}}}
		end
		m.summary.register("last",{title="Latest",source=source("pi")})
		m.summary.register("other",{title="Wrong driver",source=source("codex")})
		local stale=source("pi")
		stale.when={path="arguments.pattern",eq="main"}
		m.summary.register("stale",{title="Earlier call",source=stale})
		m.summary.register("count",{title="Calls",render=function(c)
			assert(not c.session.recorded and not c.session.items)
			for _, t in ipairs(c.session.tools) do
				assert(not t.arguments and not t.details and not t.text)
			end
			return {{kind="text",text=c.session.phase..":"..c.session.groups.tool.count}}
		end})`)
	info := callResult[proto.DaemonInfo](e.w, proto.MethodDaemonInfo, nil)
	require.That(t, len(info.PluginWidgets) == 4, info.PluginWidgets)
	m := e.warmPi(t, "first", "private user prompt")
	snap := e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && s.Meta.Stats.CacheRead == 21504
	})
	journal := filepath.Join(e.root, "wire.jsonl")
	before := len(edgeRows(t, journal))
	q := proto.SessionSummaryParams{Session: m.Session, BindingEpoch: &snap.Meta.BindingEpoch}
	got := callResult[proto.SessionSummaryResult](e.w, proto.MethodSessionSummary, q)
	require.That(t, len(edgeRows(t, journal)) == before, "summary queried the writer")
	require.That(t, len(got.Cards) == 2 && got.Cards[0].ID == "demo.count" && got.Cards[0].Text == "live:3", got)
	// Two grep calls ("main", "TODO") followed by an unrelated read.
	card := got.Cards[1]
	require.That(t, card.ID == "demo.last" && card.Title == "Latest" && len(card.Blocks) == 1 &&
		len(card.Blocks[0].Spans) == 1 && card.Blocks[0].Spans[0].Text == "TODO", card)
}

func TestSessionSummaryAccessWire(t *testing.T) {
	t.Parallel()
	f, w, _, m := summaryFakeFixture(t, "")
	q := proto.SessionSummaryParams{Session: m.Session, BindingEpoch: &m.BindingEpoch}
	for _, bad := range []any{nil, proto.SessionRef{Session: m.Session}, proto.SessionSummaryParams{Session: m.Session}, map[string]any{"bindingEpoch": 0}} {
		w.fails(proto.CodeBadRequest, proto.MethodSessionSummary, bad)
	}
	other := f.connect(t)
	other.fails(proto.CodeNotFound, proto.MethodSessionSummary, q)
	w.fails(proto.CodeNotFound, proto.MethodSessionSummary, proto.SessionSummaryParams{Session: m.Session, BindingEpoch: new(m.BindingEpoch + 1)})
	got := callResult[proto.SessionSummaryResult](w, proto.MethodSessionSummary, q)
	require.That(t, got.Revision != 0 && got.Cards != nil && len(got.Cards) == 0, got)
	w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: m.Session}, nil)
	w.fails(proto.CodeNotFound, proto.MethodSessionSummary, q)
}
