package plugin

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	lua "github.com/yuin/gopher-lua"

	"github.com/yaocccc/mogu/internal/require"
)

const sample = `return {id="demo", description="Test", onLoad=function(m)
    assert(not os and not io and not package and not require and not debug)
    assert(not print and not dofile and not loadfile and not loadstring and not load)
    assert(not string.rep and not ("foo").rep)
    local count=0
    m.on("turn.completed", function(e)
        assert(e.event=="turn.completed" and e.backend=="pi")
        count=count+1
    end)
    m.command("show", function(ctx)
        ctx:notify(tostring(count))
        ctx:set_editor("draft "..ctx.args)
    end)
    m.command("add", function(ctx) count=count+1 end)
end}`

func write(t *testing.T, dir, path, code string) string {
	t.Helper()
	path = filepath.Join(dir, "plugins", path)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, []byte(code), 0600))
	return path
}

// newTestManager returns a manager over a fresh state directory, closed on cleanup.
func newTestManager(t *testing.T) (*Manager, string) {
	dir := t.TempDir()
	m := New(dir)
	t.Cleanup(m.Close)
	return m, dir
}

func TestReplacementOrdersCallbacksPerPlugin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, dir := newTestManager(t)
		write(t, dir, "demo.lua", sample)
		write(t, dir, "peer.lua", strings.Replace(sample, `"demo"`, `"peer"`, 1))
		require.NoError(t, m.Reload([]string{"demo"}))
		unloading, release := make(chan struct{}), make(chan struct{})
		old := m.active["demo"]
		old.onUnload = old.L.NewFunction(func(*lua.LState) int {
			close(unloading)
			<-release
			return 0
		})
		reloaded, ran := make(chan error, 1), make(chan error, 1)
		go func() { reloaded <- m.Reload([]string{"demo", "peer"}) }()
		<-unloading
		go func() {
			_, err := m.Run(t.Context(), "demo.add", "")
			ran <- err
		}()
		synctest.Wait()
		if len(ran) != 0 {
			t.Error("replacement command ran during onUnload")
		}
		run(t, m, "peer.add", "", Result{}) // no cross-plugin barrier
		close(release)
		require.NoError(t, <-reloaded)
		require.NoError(t, <-ran)
		run(t, m, "demo.show", "", Result{Notify: "1", Editor: "draft "})
	})
}

func TestPluginRemovedAPIs(t *testing.T) {
	for _, name := range []string{"plan", "backend", "accounts", "dashboard", "usage", "sidebar", "action"} {
		t.Run(name, func(t *testing.T) {
			m, dir := newTestManager(t)
			write(t, dir, "demo.lua", `return {id="demo", description="Test", onLoad=function(m)
				assert(m.`+name+` == nil)
			end}`)
			require.NoError(t, m.Reload([]string{"demo"}))
		})
	}
}

func TestPluginLifecycle(t *testing.T) {
	m, dir := newTestManager(t)
	write(t, dir, "demo.lua", sample)
	write(t, dir, "abc/init.lua", strings.Replace(sample, `"demo"`, `"abc"`, 1))
	require.That(t, len(m.Commands()) == 0, "unexpected automatic registration")
	require.NoError(t, m.Reload([]string{"demo", "abc"}))
	names := m.Commands()
	require.That(t, slices.Equal(names, []string{"abc.add", "abc.show", "demo.add", "demo.show"}), names)
	show := func(want string) {
		t.Helper()
		got, err := m.Run(t.Context(), "demo.show", "here")
		require.Thatf(t, err == nil && got == (Result{Notify: want, Editor: "draft here"}), "show = %+v, %v", got, err)
	}
	show("0")
	m.emit("turn.completed", map[string]string{"backend": "pi", "event": "spoof"}, nil)
	show("1")
	_, err := m.Run(t.Context(), "demo.add", "")
	require.NoError(t, err)
	show("2")
	// Synchronize with the other VM's event queue as well.
	r, err := m.Run(t.Context(), "abc.show", "")
	require.That(t, err == nil && r.Notify == "1", "plugins shared state or lost event", r, err)
	write(t, dir, "demo.lua", `return {id="demo", description="Test", onLoad=function() error("secret") end}`)
	err = m.Reload([]string{"demo"})
	require.That(t, err != nil && !strings.Contains(err.Error(), "secret"), err)
	show("2")
	_, err = m.Run(t.Context(), "abc.show", "")
	require.That(t, err != nil && slices.Equal(m.IDs(), []string{"demo"}), "disabled plugin not removed")
	write(t, dir, "demo.lua", sample)
	require.NoError(t, m.Reload([]string{"demo"}))
	show("0")
	err = m.Reload(nil)
	require.That(t, err == nil && len(m.Commands())+len(m.IDs()) == 0, "did not unload", err)
}

func TestPluginOptionalLifecycle(t *testing.T) {
	m, dir := newTestManager(t)
	for _, hooks := range []string{"", `onUnload=function(m) m.config.done = true end`, `
		onLoad=function(m) m.config.loaded = m end,
		onUnload=function(m) m.config.done = (m.config.loaded == m) end`,
	} {
		write(t, dir, "demo.lua", `return {id="demo", description="Test", `+hooks+`}`)
		require.NoError(t, m.Reload([]string{"demo"}))
		config := m.active["demo"].config
		require.NoError(t, m.Reload(nil))
		if hooks != "" {
			require.That(t, config.RawGetString("done") == lua.LTrue, "onUnload did not receive the plugin API")
		}
	}
}

func TestPluginSpecErrors(t *testing.T) {
	m, dir := newTestManager(t)
	write(t, dir, "demo.lua", sample)
	require.NoError(t, m.ReloadOne("demo"))
	for _, fields := range []string{
		`id="demo"`, `description="Test"`, `id="other", description="Test"`,
		`id="demo", description=1`, `id="demo", description="Test", version=2`,
		`id="demo", description="Test", name={}`, `id="demo", description="Test", descriptionZh=false`,
		`id="demo", description="Test", onLoad=true`, `id="demo", description="Test", onUnload="SECRET"`,
	} {
		write(t, dir, "demo.lua", `return {`+fields+`}`)
		err := m.ReloadOne("demo")
		require.Thatf(t, err != nil && !strings.Contains(err.Error(), "SECRET"), "invalid spec %q: %v", fields, err)
	}
	for _, key := range []string{"setup", "teardown", "unknown"} {
		write(t, dir, "demo.lua", `return {id="demo", description="Test", `+key+`=function() error("SECRET") end, onLoad=function() end}`)
		err := m.ReloadOne("demo")
		require.That(t, err != nil && err.Error() == "invalid plugin declaration", err)
	}
	run(t, m, "demo.show", "", Result{Notify: "0", Editor: "draft "})
}

func TestInvalidConfigurationAndSource(t *testing.T) {
	for _, ids := range [][]string{{""}, {"foo", "foo"}, {"a.b"}, {"../secret"}, {"X"}, {strings.Repeat("x", 33)}, make([]string, 17)} {
		err := ValidateIDs(ids)
		require.Thatf(t, err != nil && !strings.Contains(err.Error(), "secret"), "%q: %v", ids, err)
	}
	m, dir := newTestManager(t)
	bad := func() {
		t.Helper()
		err := m.Reload([]string{"demo"})
		require.Thatf(t, err != nil && !strings.Contains(err.Error(), "secret") && len(m.Commands()) == 0, "unsafe plugin not rejected: %v", err)
	}
	for _, code := range []string{
		`not lua secret`, `return {id="secret", description="Test"}`, `return {id="demo", description="Test", onLoad=function(m) error("secret") end}`,
		`return {id="demo", description="Test", onLoad=function(m) m.on("bad",function() end) end}`,
		`return {id="demo", description="Test", onLoad=function(m) m.command("a",type);m.command("a",type) end}`,
		`return {id="demo", description="Test", onLoad=function(m) m.command("a.b",type) end}`,
		`return {id="demo", description="Test", onLoad=function(m) m.command("a b",type) end}`,
		`return {id="demo", description="Test", onLoad=function(m) m.command("a:b",type) end}`,
		`return {id="demo", description="Test", onLoad=function(m) m.command("a/b",type) end}`,
		`return {id="demo", description="Test", onLoad=function(m) m.command("",type) end}`,
		`return {id="demo", description="Test", onLoad=function(m) m.command("a\tb",type) end}`,
		`return {id="demo", description="Test", onLoad=function(m) m.command("` + strings.Repeat("待", 33) + `",type) end}`,
		strings.Repeat(" ", maxSource) + sample,
	} {
		write(t, dir, "demo.lua", code)
		bad()
	}
	path := write(t, dir, "demo.lua", sample)
	require.NoError(t, os.Chmod(path, 0666))
	bad()
	require.NoError(t, os.Remove(path))
	target := write(t, t.TempDir(), "secret.lua", sample)
	require.NoError(t, os.Symlink(target, path))
	bad()
	require.NoError(t, os.Remove(path))
	write(t, dir, "demo.lua", sample)
	write(t, dir, "demo/init.lua", sample)
	bad()
}

func TestUnicodeCommandNames(t *testing.T) {
	m, dir := newTestManager(t)
	long := strings.Repeat("待", 32)
	write(t, dir, "demo.lua", `return {id="demo", description="Test", onLoad=function(m)
    m.command("待办", function(c) c:notify("todo "..c.args) end)
    m.command("Review_2-x", function(c) c:notify("ok") end)
    m.command("`+long+`", function(c) c:notify("long") end)
end}`)
	require.NoError(t, m.Reload([]string{"demo"}))
	got := m.Commands()
	require.That(t, slices.Equal(got, []string{"demo.Review_2-x", "demo.待办", "demo." + long}), got)
	r, err := m.Run(t.Context(), "demo.待办", "买牛奶")
	require.That(t, err == nil && r.Notify == "todo 买牛奶", r, err)
	for _, name := range []string{"demo.Review_2-x", "demo." + long} {
		if _, err := m.Run(t.Context(), name, ""); err != nil {
			t.Fatal(name, err)
		}
	}
	for _, name := range []string{"demo.待 办", "demo.a:b", "demo.a/b", "demo.", "Demo.待办", "demo." + long + "待"} {
		if _, err := m.Run(t.Context(), name, ""); err == nil {
			t.Fatal("accepted", name)
		}
	}
	// Card names keep the strict ASCII rule.
	write(t, dir, "demo.lua", `return {id="demo", description="Test", onLoad=function(m)
    m.summary.register("统计", {title="S",render=function() return {} end})
end}`)
	require.That(t, m.Reload([]string{"demo"}) != nil, "unicode card name accepted")
}

func TestBoundedCallbacksAndErrors(t *testing.T) {
	m, dir := newTestManager(t)
	write(t, dir, "slow.lua", `return {id="slow", description="Test", onLoad=function() while true do end end}`)
	write(t, dir, "demo.lua", `return {id="demo", description="Test", onLoad=function(m)
    m.command("bad",function(c) c:notify("secret");error("secret") end)
    m.command("late",function(c) m.command("oops", type) end)
    m.command("spin",function(c) while true do end end)
    m.command("escape",function(c) c:set_editor(string.char(27)) end)
    m.command("big",function(c) c:notify(c.args) end)
    m.command("ok",function(c) c:notify("ok") end)
    m.on("input.required",function(e) while true do end end)
end, onUnload=function() while true do end end}`)
	err := m.Reload([]string{"slow", "demo"})
	require.That(t, err != nil && strings.Contains(err.Error(), "slow") && strings.Contains(err.Error(), "timed out"), "missing timeout", err)
	for _, name := range []string{"bad", "late", "spin", "escape", "big", "oops"} {
		r, err := m.Run(t.Context(), "demo."+name, strings.Repeat("x", 1025))
		require.Thatf(t, err != nil && !strings.Contains(err.Error(), "secret") && r == (Result{}), "%s: %+v, %v", name, r, err)
	}
	r, err := m.Run(t.Context(), "demo.ok", "")
	require.Thatf(t, err == nil && r.Notify == "ok", "VM did not recover: %+v %v", r, err)
	for _, bidi := range []string{"\u202a", "\u202e", "\u2066", "\u2069"} {
		_, err = m.Run(t.Context(), "demo.ok", "hi"+bidi)
		require.Thatf(t, err != nil, "accepted BiDi command arg %q", bidi)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = m.Run(ctx, "demo.ok", "")
	require.That(t, err == context.Canceled, err)
	start := time.Now()
	for range 256 {
		m.emit("input.required", nil, nil)
	}
	_, err = m.Run(t.Context(), "demo.ok", "")
	require.That(t, err != nil, "expected full queue")
	m.Close()
	require.That(t, time.Since(start) <= 2*time.Second, "event submission or shutdown blocked")
}

func TestSparseIntegerKeysUseHash(t *testing.T) {
	// Check the cap first: without it the plugin below would allocate ~300 MiB.
	require.Thatf(t, lua.MaxArrayIndex == maxArrayIndex, "MaxArrayIndex = %d", lua.MaxArrayIndex)
	m, dir := newTestManager(t)
	write(t, dir, "demo.lua", `return {id="demo", description="Test", onLoad=function(m)
    local counts = {}
    m.command("count",function(c)
        counts[20260101] = (counts[20260101] or 0) + 1
        local seq = {}
        for i = 1, 3 do seq[i] = i end
        local n = 0
        for k in pairs(counts) do n = n + 1 end
        c:notify(counts[20260101]..","..#seq..","..n)
    end)
end}`)
	require.NoError(t, m.Reload([]string{"demo"}))
	for _, want := range []string{"1,3,1", "2,3,1"} {
		r, err := m.Run(t.Context(), "demo.count", "")
		require.Thatf(t, err == nil && r.Notify == want, "want %s: %+v %v", want, r, err)
	}
}

func TestConcurrentClose(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "demo.lua", sample)
	m := New(dir)
	ids := []string{"demo"}
	require.NoError(t, m.Reload(ids))
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				m.emit("turn.completed", nil, nil)
				_, _ = m.Run(t.Context(), "demo.show", "")
				m.SummaryRegistrations()
				m.Commands()
			}
		})
	}
	wg.Go(func() { _ = m.Reload(ids) })
	wg.Go(m.Close)
	wg.Wait()
	require.That(t, m.Reload(ids) != nil && len(m.Commands())+len(m.IDs()) == 0, "closed manager restarted")
}
