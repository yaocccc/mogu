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

func TestResultSettersExpireAfterCommand(t *testing.T) {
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
				m.command("next",function(c) local old=saved; saved=nil; old:`+setter+`("late") end)
				m.command("ok",function(c) saved=nil; c:notify("fresh") end)`)
			run(t, m, "demo.start", "", Result{Notify: "notice", Editor: "draft"})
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
			c:open({kind="modal",title=c.data.title,blocks={{kind="text",text="Body"}}})
		end, {snapshot="session"})`)
	run(t, m, "demo.old", "legacy", Result{Notify: "legacy"})
	run(t, m, "demo.show", "", Result{Notify: "no_session"})
	calls := 0
	read := func(ctx context.Context, source SnapshotSource) (json.RawMessage, string) {
		calls++
		require.Thatf(t, source == SnapshotSession, "reader received %d", source)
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
	m := panelPlugin(t, `m.command("show", function(c)
		if c.data then assert(c.unavailable == nil); c:notify("ok")
		else c:notify(c.unavailable) end
	end, {snapshot="session"})`)
	check := func(raw, code, want string) {
		t.Helper()
		got, err := m.RunWithSnapshot(t.Context(), "demo.show", "", func(context.Context, SnapshotSource) (json.RawMessage, string) {
			return json.RawMessage(raw), code
		})
		require.Thatf(t, err == nil && got == (Result{Notify: want}), "%d bytes, code %q: %+v, %v, want %q", len(raw), code, got, err, want)
	}
	for _, code := range []string{"no_session", "unavailable"} {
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
		m.command("show",function(c) n=n+1 end,{snapshot="session"})
		m.command("count",function(c) c:notify(tostring(n)) end)`)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := m.RunWithSnapshot(ctx, "demo.show", "", func(readCtx context.Context, _ SnapshotSource) (json.RawMessage, string) {
		_, ok := readCtx.Deadline()
		require.That(t, ok, "missing caller deadline")
		<-readCtx.Done()
		return json.RawMessage(`{}`), ""
	})
	require.That(t, errors.Is(err, context.DeadlineExceeded), err)
	_, err = m.RunWithSnapshot(ctx, "demo.show", "", func(context.Context, SnapshotSource) (json.RawMessage, string) {
		t.Fatal("read after timeout")
		return nil, ""
	})
	require.That(t, errors.Is(err, context.DeadlineExceeded), err)
	_, err = m.RunWithSnapshot(t.Context(), "demo.show", "", func(context.Context, SnapshotSource) (json.RawMessage, string) {
		// The VM and manager must both remain available to the reader.
		run(t, m, "demo.count", "", Result{Notify: "0"})
		require.NoError(t, m.ReloadOne("demo"))
		return json.RawMessage(`{}`), ""
	})
	require.Thatf(t, errors.Is(err, errClosed), "retired instance: %v", err)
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
		m.command("context", show, {snapshot="context"})`)
	run(t, m, "demo.local", "", Result{Notify: "no_session"})
	run(t, m, "demo.context", "", Result{Notify: "no_session"})
	read := func(_ context.Context, source SnapshotSource) (json.RawMessage, string) {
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

func TestPanelCommandOnly(t *testing.T) {
	for _, registration := range []string{
		`m.command("a",type,{snapshot=true})`, `m.command("a",type,true)`,
		`m.command("a",type,{snapshot=1})`, `m.command("a",type,{other=true})`,
		`m.command("a",type,{snapshot="session"},true)`,
		`m.command("a",type,{snapshot="pi"})`, `m.command("a",type,{snapshot="session",other=false})`,
		`m.command("a",type,{snapshot="Context"})`,
		`m.command("a",type,{snapshot="context",other=false})`,
	} {
		m, dir := newTestManager(t)
		write(t, dir, "demo.lua", `return {id="demo", description="Test", onLoad=function(m) `+registration+` end}`)
		require.Thatf(t, m.Reload([]string{"demo"}) != nil, "accepted %s", registration)
	}
}

func TestPluginOpenExpiresAfterCommand(t *testing.T) {
	m := panelPlugin(t, `
		local saved
		m.command("save",function(c) assert(not c.panel and c.open); saved=c end)
		m.command("next",function() saved:open({kind="modal",title="T",blocks={{kind="text",text="x"}}}) end)`)
	run(t, m, "demo.save", "", Result{})
	result, err := m.Run(t.Context(), "demo.next", "")
	require.That(t, err != nil && result == (Result{}), result, err)
}

func TestPluginOpenValidation(t *testing.T) {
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
