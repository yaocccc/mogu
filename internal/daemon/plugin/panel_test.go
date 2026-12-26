package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func panelPlugin(t *testing.T, onLoad string) *Manager {
	t.Helper()
	m, dir := newTestManager(t)
	write(t, dir, "demo.lua", `return {id="demo", description="Test", onLoad=function(m) `+onLoad+` end}`)
	require.NoError(t, m.Reload([]string{"demo"}))
	return m
}

func TestResultSettersExpireBeforeRender(t *testing.T) {
	t.Parallel()
	for _, setter := range []string{"notify", "set_editor"} {
		t.Run(setter, func(t *testing.T) {
			m := panelPlugin(t, `
				local saved
				local function start(c)
					saved=c
					c:notify("notice")
					c:set_editor("draft")
				end
				m.command("start",start)
				m.action("click",start)
				m.command("next",function(c) local old=saved; saved=nil; old:`+setter+`("late") end)
				m.command("ok",function(c) saved=nil; c:notify("fresh") end)
				m.dashboard.register("card",{title="Card",render=function()
					if saved then saved:`+setter+`("render") end
					return {{kind="button",label="Run",on={click={action="click"}}}}
				end})`)
			card := m.Cards()[0]
			if got, err := m.Run(t.Context(), "demo.start", ""); err == nil || got != (Result{}) {
				t.Errorf("retained command write: %+v, %v", got, err)
			}
			if got, err := m.Act(t.Context(), card.ID, cardBlocks(t, card)[0].Action.ID); err == nil || got != (Result{}) {
				t.Errorf("retained action write: %+v, %v", got, err)
			}
			if got, err := m.Run(t.Context(), "demo.next", ""); err == nil || got != (Result{}) {
				t.Errorf("write from a later job: %+v, %v", got, err)
			}
			run(t, m, "demo.ok", "", Result{Notify: "fresh"})
		})
	}
}

func TestPanelSnapshotOptIn(t *testing.T) {
	t.Parallel()
	m := panelPlugin(t, `
		local function plain(c)
			assert(c.data == nil and c.unavailable == nil)
			c:notify(c.args)
		end
		m.command("old", plain)
		m.command("off", plain, {snapshot=false})
		m.command("show", function(c)
			if c.unavailable then assert(c.data == nil); c:notify(c.unavailable); return end
			assert(c.data.rows[1].ok and c.data.rows[1].n == 2.5 and #c.data.empty == 0)
			c:notify(c.data.title)
			c:set_editor(c.args)
			c:open({kind="modal",title=c.data.title,blocks={{kind="text",text="Body"}}})
		end, {snapshot="session"})`)
	run(t, m, "demo.old", "legacy", Result{Notify: "legacy"})
	run(t, m, "demo.show", "", Result{Notify: "no_session"})
	calls := 0
	read := func(ctx context.Context, id string, source SnapshotSource) (json.RawMessage, string) {
		calls++
		require.Thatf(t, id == "demo" && source == SnapshotSession, "reader received %q, %d", id, source)
		return json.RawMessage(`{"title":"标题","rows":[{"ok":true,"n":2.5}],"empty":[]}`), ""
	}
	for _, name := range []string{"demo.old", "demo.off"} {
		got, err := m.RunWithSnapshot(t.Context(), name, "ok", read)
		require.Thatf(t, err == nil && got == (Result{Notify: "ok"}), "%s: %+v, %v", name, got, err)
	}
	for _, name := range []string{"demo.unknown", "missing.show", "demo.show.extra"} {
		if _, err := m.RunWithSnapshot(t.Context(), name, "", read); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	if _, err := m.RunWithSnapshot(t.Context(), "demo.show", "\x00", read); err == nil || calls != 0 {
		t.Fatalf("invalid command or unwanted read: %v, calls=%d", err, calls)
	}
	got, err := m.RunWithSnapshot(t.Context(), "demo.show", "draft", read)
	want := Result{Notify: "标题", Editor: "draft", Open: `{"container":"modal","title":"标题","blocks":[{"kind":"text","text":"Body"}]}`}
	require.Thatf(t, err == nil && got == want && calls == 1, "got %+v, %v, calls=%d", got, err, calls)
}

func TestSnapshotBoundsAndUnavailable(t *testing.T) {
	t.Parallel()
	m := panelPlugin(t, `m.command("show", function(c)
		if c.data then assert(c.unavailable == nil); c:notify("ok")
		else c:notify(c.unavailable) end
	end, {snapshot="session"})`)
	check := func(raw, code, want string) {
		t.Helper()
		got, err := m.RunWithSnapshot(t.Context(), "demo.show", "", func(context.Context, string, SnapshotSource) (json.RawMessage, string) {
			return json.RawMessage(raw), code
		})
		require.Thatf(t, err == nil && got == (Result{Notify: want}), "%d bytes, code %q: %+v, %v, want %q", len(raw), code, got, err, want)
	}
	for _, code := range []string{"no_session", "not_live", "unsupported", "unavailable"} {
		check(`{"ignored":true}`, code, code)
	}
	check(`{"ignored":true}`, "private backend error", "unavailable")
	limit := `{}` + strings.Repeat(" ", (128<<10)-2)
	check(limit, "", "ok")
	nested := func(n int) string { return strings.Repeat(`{"x":`, n) + `1` + strings.Repeat(`}`, n) }
	check(nested(16), "", "ok")
	for _, raw := range []string{limit + " ", nested(17), "", "null", "[]", "{}{}", "{", `{"n":1e999}`, `{"x":null}`, `{"x":1,"x":2}`, "{\"x\":\"\xff\"}"} {
		check(raw, "", "unavailable")
	}
}

func TestSnapshotDeadlineAndReload(t *testing.T) {
	t.Parallel()
	m := panelPlugin(t, `local n=0
		m.command("show",function(c) n=n+1 end,{snapshot="session"})
		m.command("count",function(c) c:notify(tostring(n)) end)`)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := m.RunWithSnapshot(ctx, "demo.show", "", func(readCtx context.Context, _ string, _ SnapshotSource) (json.RawMessage, string) {
		_, ok := readCtx.Deadline()
		require.That(t, ok, "missing caller deadline")
		<-readCtx.Done()
		return json.RawMessage(`{}`), ""
	})
	require.That(t, errors.Is(err, context.DeadlineExceeded), err)
	_, err = m.RunWithSnapshot(ctx, "demo.show", "", func(context.Context, string, SnapshotSource) (json.RawMessage, string) {
		t.Fatal("read after timeout")
		return nil, ""
	})
	require.That(t, errors.Is(err, context.DeadlineExceeded), err)
	_, err = m.RunWithSnapshot(t.Context(), "demo.show", "", func(context.Context, string, SnapshotSource) (json.RawMessage, string) {
		// The VM and manager must both remain available to the reader.
		run(t, m, "demo.count", "", Result{Notify: "0"})
		require.NoError(t, m.ReloadOne("demo"))
		return json.RawMessage(`{}`), ""
	})
	require.Thatf(t, errors.Is(err, errClosed), "retired instance: %v", err)
	run(t, m, "demo.count", "", Result{Notify: "0"})
}

func TestPanelSessionSnapshot(t *testing.T) {
	t.Parallel()
	m := panelPlugin(t, `
		local function show(c)
			if c.unavailable then assert(c.data == nil); c:notify(c.unavailable); return end
			assert(c.unavailable == nil)
			c:notify(c.data.kind)
			c.data.kind = "changed"
		end
		m.command("local", show, {snapshot="session"})
		m.command("context", show, {snapshot="context"})`)
	run(t, m, "demo.local", "", Result{Notify: "no_session"})
	run(t, m, "demo.context", "", Result{Notify: "no_session"})
	read := func(_ context.Context, id string, source SnapshotSource) (json.RawMessage, string) {
		require.That(t, id == "demo", id)
		switch source {
		case SnapshotSession:
			return json.RawMessage(`{"kind":"session"}`), ""
		case SnapshotContext:
			return json.RawMessage(`{"kind":"context"}`), ""
		}
		t.Fatalf("source %d", source)
		return nil, ""
	}
	for _, tc := range []struct{ command, want string }{
		{"local", "session"}, {"context", "context"},
		{"local", "session"}, {"context", "context"},
	} {
		got, err := m.RunWithSnapshot(t.Context(), "demo."+tc.command, "", read)
		require.Thatf(t, err == nil && got.Notify == tc.want, "%s: %+v, %v", tc.command, got, err)
	}
}

func TestPanelLegacyExtensionSnapshotCompat(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	write(t, dir, "legacy.lua", `return {
		id = "legacy",
		description = "Plugin with plain and snapshot=true commands",
		onLoad = function(m)
			m.command("plain", function(c)
				assert(c.data == nil and c.unavailable == nil)
				c:notify("plain:" .. c.args)
			end)
			m.command("ext", function(c)
				if c.unavailable then
					assert(c.data == nil)
					c:notify("degraded:" .. c.unavailable)
					return
				end
				c:notify("unexpected-data")
			end, {snapshot = true})
		end,
	}`)
	require.NoError(t, m.Reload([]string{"legacy"}))
	run(t, m, "legacy.plain", "ok", Result{Notify: "plain:ok"})
	run(t, m, "legacy.ext", "", Result{Notify: "degraded:no_session"})
	got, err := m.RunWithSnapshot(t.Context(), "legacy.ext", "", func(_ context.Context, id string, source SnapshotSource) (json.RawMessage, string) {
		require.Thatf(t, id == "legacy" && source == SnapshotExtension, "id=%q source=%d", id, source)
		return nil, "unsupported"
	})
	require.Thatf(t, err == nil && got == (Result{Notify: "degraded:unsupported"}), "got %+v, %v", got, err)
	got, err = m.RunWithSnapshot(t.Context(), "legacy.ext", "", func(_ context.Context, id string, source SnapshotSource) (json.RawMessage, string) {
		require.Thatf(t, id == "legacy" && source == SnapshotExtension, "id=%q source=%d", id, source)
		return nil, "unavailable"
	})
	require.Thatf(t, err == nil && got == (Result{Notify: "degraded:unavailable"}), "got %+v, %v", got, err)
}

func TestPanelCommandOnly(t *testing.T) {
	t.Parallel()
	for _, registration := range []string{
		`m.action("a",type,{snapshot=true})`, `m.command("a",type,true)`,
		`m.command("a",type,{snapshot=1})`, `m.command("a",type,{other=true})`,
		`m.command("a",type,{snapshot=true},true)`, `m.action("a",type,{snapshot="session"})`,
		`m.command("a",type,{snapshot="pi"})`, `m.command("a",type,{snapshot="session",other=false})`,
		`m.action("a",type,{snapshot="context"})`, `m.command("a",type,{snapshot="Context"})`,
		`m.command("a",type,{snapshot="context",other=false})`,
	} {
		m, dir := newTestManager(t)
		write(t, dir, "demo.lua", `return {id="demo", description="Test", onLoad=function(m) `+registration+` end}`)
		require.Thatf(t, m.Reload([]string{"demo"}) != nil, "accepted %s", registration)
	}
	m := panelPlugin(t, `
		local function click(c) assert(not c.panel and c.open and not c.data and not c.unavailable) end
		m.action("a",click)
		m.command("cmd",click,{snapshot="session"})
		m.dashboard.register("card",{title="Card",render=function()
			return {{kind="button",label="a",on={click={action="a"}}},{kind="button",label="c",on={click={command="cmd"}}}}
		end})`)
	c := m.Cards()[0]
	buttons := cardBlocks(t, c)
	require.That(t, len(buttons) == 2)
	for _, b := range buttons {
		_, err := m.Act(t.Context(), c.ID, b.Action.ID)
		require.NoError(t, err)
	}
}

func TestPluginOpenCannotBeSetDuringRender(t *testing.T) {
	t.Parallel()
	m := panelPlugin(t, `
		local saved
		m.command("show",function(c) saved=c end)
		m.dashboard.register("card",{title="Card",render=function()
			if saved then saved:open({kind="modal",title="late",blocks={{kind="line",text="late"}}}) end
			return {{kind="text",text="ok"}}
		end})`)
	got, err := m.Run(t.Context(), "demo.show", "")
	require.Thatf(t, err != nil && got == (Result{}), "late open: %+v, %v", got, err)
}

func TestPluginOpenValidation(t *testing.T) {
	t.Parallel()
	m := panelPlugin(t, `m.command("show",function(c)
		local a=c.args
		local leaf={kind="text",text="ok"}
		local v={kind="modal",title="Test",blocks={leaf}}
		c:notify("discard")
		if a=="cycle" then v.blocks={v}
		elseif a=="alias" then v.blocks={leaf,leaf}
		elseif a=="nonfinite" then v.blocks={{kind="meter",label="x",percent=0/0}}
		elseif a=="scalar" then v="secret"
		elseif a=="array" then v={1,2}
		elseif a=="function" then leaf.text=type
		elseif a=="receiver" then c.open({},v); return
		elseif a=="twice" then c:open(v)
		elseif a=="kind" then v.kind="panel"
		elseif a=="title" then v.title="x\ny"
		elseif a=="unknown" then v.extra=true
		elseif a=="empty" then v.blocks={}
		elseif a=="action" then leaf.on={click={command="show"}}
		elseif a=="nested" then v.blocks={{kind="list",rows={{text="x",actions={{command="show",label="Run"}}}}}}
		elseif a=="over" or a=="escaped" or a=="large" then
			local s=a=="escaped" and "<" or "x"
			for i=1,16 do s=s..s end
			for i=1,(a=="over" and 4 or 3) do v.blocks[i]={kind="text",text=s} end
		end
		c:open(v)
	end)`)
	for _, a := range []string{"over", "escaped", "cycle", "alias", "nonfinite", "scalar", "array", "function", "receiver", "twice", "kind", "title", "unknown", "empty", "action", "nested"} {
		if got, err := m.Run(t.Context(), "demo.show", a); err == nil || got != (Result{}) {
			t.Fatalf("invalid %s: open bytes=%d, %v", a, len(got.Open), err)
		}
	}
	got, err := m.Run(t.Context(), "demo.show", "large")
	require.Thatf(t, err == nil && len(got.Open) > 192<<10 && len(got.Open) <= 256<<10 && json.Valid([]byte(got.Open)), "large: bytes=%d, %v", len(got.Open), err)
}

func TestPluginBindRegistration(t *testing.T) {
	t.Parallel()
	for _, spec := range []string{
		`"unknown",{command="show"}`, `"header.ctx_stat",{command="demo.show"}`,
		`"header.ctx_stat",{command="missing"}`, `"header.ctx_stat",{command="show",args="x"}`,
		`"header.ctx_stat",{action="private"}`, `"header.ctx_stat",{}`, `"header.ctx_stat",{command="show"},true`,
	} {
		m, dir := newTestManager(t)
		write(t, dir, "demo.lua", `return {id="demo",description="Test",onLoad=function(m)
			m.command("show",type); m.action("private",type); m.bind(`+spec+`)
		end}`)
		require.That(t, m.Reload([]string{"demo"}) != nil, spec)
	}
}

func TestPluginBindingSnapshotRace(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	write(t, dir, "demo.lua", `return {id="demo",description="Test",onLoad=function(m)
		local n=0
		m.command("show",function(c) n=n+1 end,{snapshot="session"})
		m.command("count",function(c) c:notify(tostring(n)) end)
		m.bind("header.ctx_stat",{command="show"})
	end}`)
	write(t, dir, "a.lua", `return {id="a",description="Test",onLoad=function(m)
		m.command("show",type)
		m.bind("header.ctx_stat",{command="show"})
	end}`)
	require.NoError(t, m.Reload([]string{"demo"}))
	for _, replace := range []bool{true, false} {
		_, bindings := m.Registry()
		b := bindings["header.ctx_stat"]
		_, err := m.RunCommand(t.Context(), b.Command, "", "forged", func(context.Context, string, SnapshotSource) (json.RawMessage, string) {
			t.Fatal("forged activation read a snapshot")
			return nil, ""
		})
		require.That(t, err != nil)
		_, err = m.RunCommand(t.Context(), b.Command, "", b.ID, func(context.Context, string, SnapshotSource) (json.RawMessage, string) {
			if replace {
				require.NoError(t, m.ReloadOne("demo"))
			} else {
				require.NoError(t, m.SetEnabled("a", true, func() error { return nil }))
			}
			return json.RawMessage(`{}`), ""
		})
		require.That(t, err != nil, "stale activation")
		run(t, m, "demo.count", "", Result{Notify: "0"})
	}
}
