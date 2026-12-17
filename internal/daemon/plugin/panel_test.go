package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func panelPlugin(t *testing.T, setup string) *Manager {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "demo.lua", `return {id="demo",setup=function(m) `+setup+` end}`)
	m := New(dir, nil)
	t.Cleanup(m.Close)
	if err := m.Reload([]string{"demo"}); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestResultSettersExpireBeforeRender(t *testing.T) {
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
					return {text="open",actions={{text="click",label="Run",action="click"}}}
				end})`)
			card := m.Cards()[0]
			if got, err := m.Run(t.Context(), "demo.start", ""); err == nil || got != (Result{}) {
				t.Errorf("retained command write: %+v, %v", got, err)
			}
			if got, err := m.Act(t.Context(), card.ID, card.Actions[0].ID); err == nil || got != (Result{}) {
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
			c:panel({items={c.data.title, c.data.empty}})
		end, {snapshot=true})`)
	run(t, m, "demo.old", "legacy", Result{Notify: "legacy"})
	run(t, m, "demo.show", "", Result{Notify: "no_session"})
	calls := 0
	read := func(ctx context.Context, id string, source SnapshotSource) (json.RawMessage, string) {
		calls++
		if id != "demo" || source != SnapshotExtension {
			t.Fatalf("reader received %q, %d", id, source)
		}
		return json.RawMessage(`{"title":"标题","rows":[{"ok":true,"n":2.5}],"empty":[]}`), ""
	}
	for _, name := range []string{"demo.old", "demo.off"} {
		got, err := m.RunWithSnapshot(t.Context(), name, "ok", read)
		if err != nil || got != (Result{Notify: "ok"}) {
			t.Fatalf("%s: %+v, %v", name, got, err)
		}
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
	want := Result{Notify: "标题", Editor: "draft", Panel: `{"items":["标题",[]]}`}
	if err != nil || got != want || calls != 1 {
		t.Fatalf("got %+v, %v, calls=%d", got, err, calls)
	}
}

func TestSnapshotBoundsAndUnavailable(t *testing.T) {
	m := panelPlugin(t, `m.command("show", function(c)
		if c.data then assert(c.unavailable == nil); c:notify("ok")
		else c:notify(c.unavailable) end
	end, {snapshot=true})`)
	check := func(raw, code, want string) {
		t.Helper()
		got, err := m.RunWithSnapshot(t.Context(), "demo.show", "", func(context.Context, string, SnapshotSource) (json.RawMessage, string) {
			return json.RawMessage(raw), code
		})
		if err != nil || got != (Result{Notify: want}) {
			t.Fatalf("%d bytes, code %q: %+v, %v, want %q", len(raw), code, got, err, want)
		}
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
	m := panelPlugin(t, `local n=0
		m.command("show",function(c) n=n+1 end,{snapshot=true})
		m.command("count",function(c) c:notify(tostring(n)) end)`)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := m.RunWithSnapshot(ctx, "demo.show", "", func(readCtx context.Context, _ string, _ SnapshotSource) (json.RawMessage, string) {
		if _, ok := readCtx.Deadline(); !ok {
			t.Fatal("missing caller deadline")
		}
		<-readCtx.Done()
		return json.RawMessage(`{}`), ""
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	_, err = m.RunWithSnapshot(ctx, "demo.show", "", func(context.Context, string, SnapshotSource) (json.RawMessage, string) {
		t.Fatal("read after timeout")
		return nil, ""
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	_, err = m.RunWithSnapshot(t.Context(), "demo.show", "", func(context.Context, string, SnapshotSource) (json.RawMessage, string) {
		// The VM and manager must both remain available to the reader.
		run(t, m, "demo.count", "", Result{Notify: "0"})
		if err := m.ReloadOne("demo"); err != nil {
			t.Fatal(err)
		}
		return json.RawMessage(`{}`), ""
	})
	if !errors.Is(err, errClosed) {
		t.Fatalf("retired instance: %v", err)
	}
	run(t, m, "demo.count", "", Result{Notify: "0"})
}

func TestPanelSessionSnapshot(t *testing.T) {
	m := panelPlugin(t, `
		local function show(c)
			if c.unavailable then assert(c.data == nil); c:notify(c.unavailable); return end
			assert(c.unavailable == nil)
			c:notify(c.data.kind)
			c.data.kind = "changed"
		end
		m.command("local", show, {snapshot="session"})
		m.command("context", show, {snapshot="context"})
		m.command("remote", show, {snapshot=true})`)
	run(t, m, "demo.local", "", Result{Notify: "no_session"})
	run(t, m, "demo.context", "", Result{Notify: "no_session"})
	read := func(_ context.Context, id string, source SnapshotSource) (json.RawMessage, string) {
		if id != "demo" {
			t.Fatal(id)
		}
		switch source {
		case SnapshotSession:
			return json.RawMessage(`{"kind":"session"}`), ""
		case SnapshotContext:
			return json.RawMessage(`{"kind":"context"}`), ""
		case SnapshotExtension:
			return json.RawMessage(`{"kind":"extension"}`), ""
		}
		t.Fatalf("source %d", source)
		return nil, ""
	}
	for _, tc := range []struct{ command, want string }{
		{"local", "session"}, {"context", "context"}, {"remote", "extension"},
		{"local", "session"}, {"context", "context"},
	} {
		got, err := m.RunWithSnapshot(t.Context(), "demo."+tc.command, "", read)
		if err != nil || got.Notify != tc.want {
			t.Fatalf("%s: %+v, %v", tc.command, got, err)
		}
	}
}

func TestPanelCommandOnly(t *testing.T) {
	for _, registration := range []string{
		`m.action("a",type,{snapshot=true})`, `m.command("a",type,true)`,
		`m.command("a",type,{snapshot=1})`, `m.command("a",type,{other=true})`,
		`m.command("a",type,{snapshot=true},true)`, `m.action("a",type,{snapshot="session"})`,
		`m.command("a",type,{snapshot="pi"})`, `m.command("a",type,{snapshot="session",other=false})`,
		`m.action("a",type,{snapshot="context"})`, `m.command("a",type,{snapshot="Context"})`,
		`m.command("a",type,{snapshot="context",other=false})`,
	} {
		dir := t.TempDir()
		write(t, dir, "demo.lua", `return {id="demo",setup=function(m) `+registration+` end}`)
		m := New(dir, nil)
		t.Cleanup(m.Close)
		if err := m.Reload([]string{"demo"}); err == nil {
			t.Fatalf("accepted %s", registration)
		}
	}
	m := panelPlugin(t, `
		local function click(c) assert(not c.panel and not c.data and not c.unavailable) end
		m.action("a",click)
		m.command("cmd",click,{snapshot=true})
		m.dashboard.register("card",{title="Card",render=function()
			return {text="Card",actions={{text="a",label="a",action="a"},{text="c",label="c",command="cmd"}}}
		end})`)
	c := m.Cards()[0]
	for _, a := range c.Actions {
		if _, err := m.Act(t.Context(), c.ID, a.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPanelCannotBeSetDuringRender(t *testing.T) {
	m := panelPlugin(t, `
		local saved
		m.command("show",function(c) saved=c end)
		m.dashboard.register("card",{title="Card",render=function()
			if saved then saved:panel({title="late"}) end
			return "ok"
		end})`)
	if got, err := m.Run(t.Context(), "demo.show", ""); err == nil || got != (Result{}) {
		t.Fatalf("late panel: %+v, %v", got, err)
	}
}

func TestPanelBoundedJSON(t *testing.T) {
	m := panelPlugin(t, `m.command("show",function(c)
		local a=c.args
		if a=="limit" or a=="over" then
			local s="x"
			for i=1,18 do s=s..s end
			c:panel({x=string.sub(s,1,#s-(a=="limit" and 8 or 7))})
			return
		end
		c:notify("discard")
		if a=="cycle" then local t={}; t.self=t; c:panel(t)
		elseif a=="nonfinite" then c:panel({x=0/0})
		elseif a=="scalar" then c:panel("secret")
		elseif a=="array" then c:panel({1,2})
		elseif a=="function" then c:panel({x=type})
		elseif a=="receiver" then c.panel({}, {}) end
	end)`)
	for _, a := range []string{"over", "cycle", "nonfinite", "scalar", "array", "function", "receiver"} {
		if got, err := m.Run(t.Context(), "demo.show", a); err == nil || got != (Result{}) {
			t.Fatalf("invalid %s: panel bytes=%d, %v", a, len(got.Panel), err)
		}
	}
	got, err := m.Run(t.Context(), "demo.show", "limit")
	if err != nil || len(got.Panel) != 256<<10 || !json.Valid([]byte(got.Panel)) {
		t.Fatalf("at limit: panel bytes=%d, %v", len(got.Panel), err)
	}
}
