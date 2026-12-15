package plugin

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	lua "github.com/yuin/gopher-lua"
)

const sample = `return {id="demo", setup=function(m)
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
    m.dashboard.register("stats", {title="Stats",render=function() return "Count:\n"..count end})
end}`

func write(t *testing.T, dir, path, code string) string {
	t.Helper()
	path = filepath.Join(dir, "plugins", path)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPluginLifecycle(t *testing.T) {
	dir := t.TempDir()
	var n atomic.Int32
	var m *Manager
	m = New(dir, func() { m.Cards(); n.Add(1) })
	defer m.Close()
	write(t, dir, "demo.lua", sample)
	write(t, dir, "abc/init.lua", strings.Replace(sample, `"demo"`, `"abc"`, 1))
	if len(m.Commands()) != 0 {
		t.Fatal("unexpected automatic registration")
	}
	if err := m.Reload([]string{"demo", "abc"}); err != nil {
		t.Fatal(err)
	}
	if names := m.Commands(); !slices.Equal(names, []string{"abc.add", "abc.show", "demo.add", "demo.show"}) {
		t.Fatal(names)
	}
	cards := m.Cards()
	if len(cards) != 2 || !cards[0].equal(Card{ID: "abc.stats", Title: "Stats", Text: "Count:\n0"}) || cards[1].ID != "demo.stats" {
		t.Fatal(cards)
	}
	cards[1].Text = "not cached"
	if m.Cards()[1].Text != "Count:\n0" {
		t.Fatal("cache not protected")
	}
	show := func(want string) {
		t.Helper()
		got, err := m.Run(t.Context(), "demo.show", "here")
		if err != nil || got != (Result{Notify: want, Editor: "draft here"}) {
			t.Fatalf("show = %+v, %v", got, err)
		}
	}
	show("0")
	if n.Load() != 1 {
		t.Fatal("unexpected change")
	}
	m.Emit("turn.completed", map[string]string{"backend": "pi", "event": "spoof"})
	show("1")
	if _, err := m.Run(t.Context(), "demo.add", ""); err != nil || m.Cards()[1].Text != "Count:\n2" {
		t.Fatal("command did not update cards", err)
	}
	// Synchronize with the other VM's event queue as well.
	if r, err := m.Run(t.Context(), "abc.show", ""); err != nil || r.Notify != "1" {
		t.Fatal("plugins shared state or lost event", r, err)
	}
	if n.Load() != 4 {
		t.Fatalf("change count = %d", n.Load())
	}
	write(t, dir, "demo.lua", `error("secret")`)
	if err := m.Reload([]string{"demo"}); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
	show("2")
	if _, err := m.Run(t.Context(), "abc.show", ""); err == nil || len(m.Cards()) != 1 {
		t.Fatal("disabled plugin not removed")
	}
	write(t, dir, "demo.lua", sample)
	if err := m.Reload([]string{"demo"}); err != nil {
		t.Fatal(err)
	}
	show("0")
	if err := m.Reload(nil); err != nil || len(m.Commands())+len(m.Cards()) != 0 {
		t.Fatal("did not unload", err)
	}
}

func TestInvalidConfigurationAndSource(t *testing.T) {
	for _, ids := range [][]string{{""}, {"foo", "foo"}, {"a.b"}, {"../secret"}, {"X"}, {strings.Repeat("x", 33)}, make([]string, 17)} {
		if err := ValidateIDs(ids); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("%q: %v", ids, err)
		}
	}
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	bad := func() {
		t.Helper()
		if err := m.Reload([]string{"demo"}); err == nil || strings.Contains(err.Error(), "secret") || len(m.Commands()) != 0 {
			t.Fatalf("unsafe plugin not rejected: %v", err)
		}
	}
	for _, code := range []string{
		`not lua secret`, `return {id="secret"}`, `return {id="demo",setup=function(m) error("secret") end}`,
		`return {id="demo",setup=function(m) m.on("bad",function() end) end}`,
		`return {id="demo",setup=function(m) m.command("a",type);m.command("a",type) end}`,
		`return {id="demo",setup=function(m) m.command("a.b",type) end}`,
		`return {id="demo",setup=function(m) m.command("a b",type) end}`,
		`return {id="demo",setup=function(m) m.command("a:b",type) end}`,
		`return {id="demo",setup=function(m) m.command("a/b",type) end}`,
		`return {id="demo",setup=function(m) m.command("",type) end}`,
		`return {id="demo",setup=function(m) m.command("a\tb",type) end}`,
		`return {id="demo",setup=function(m) m.command("` + strings.Repeat("待", 33) + `",type) end}`,
		strings.Repeat(" ", maxSource) + sample,
	} {
		write(t, dir, "demo.lua", code)
		bad()
	}
	path := write(t, dir, "demo.lua", sample)
	if err := os.Chmod(path, 0666); err != nil {
		t.Fatal(err)
	}
	bad()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	target := write(t, t.TempDir(), "secret.lua", sample)
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	bad()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "demo.lua", sample)
	write(t, dir, "demo/init.lua", sample)
	bad()
}

func TestUnicodeCommandNames(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	long := strings.Repeat("待", 32)
	write(t, dir, "demo.lua", `return {id="demo",setup=function(m)
    m.command("待办", function(c) c:notify("todo "..c.args) end)
    m.command("Review_2-x", function(c) c:notify("ok") end)
    m.command("`+long+`", function(c) c:notify("long") end)
    m.dashboard.register("stats", {title="S",render=function() return "" end})
end}`)
	if err := m.Reload([]string{"demo"}); err != nil {
		t.Fatal(err)
	}
	if got := m.Commands(); !slices.Equal(got, []string{"demo.Review_2-x", "demo.待办", "demo." + long}) {
		t.Fatal(got)
	}
	if r, err := m.Run(t.Context(), "demo.待办", "买牛奶"); err != nil || r.Notify != "todo 买牛奶" {
		t.Fatal(r, err)
	}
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
	write(t, dir, "demo.lua", `return {id="demo",setup=function(m)
    m.dashboard.register("统计", {title="S",render=function() return "" end})
end}`)
	if err := m.Reload([]string{"demo"}); err == nil {
		t.Fatal("unicode card name accepted")
	}
}

func TestBoundedCallbacksAndErrors(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	write(t, dir, "slow.lua", `while true do end`)
	write(t, dir, "demo.lua", `return {id="demo",setup=function(m)
    m.command("bad",function(c) c:notify("secret");error("secret") end)
    m.command("late",function(c) m.command("oops", type) end)
    m.command("spin",function(c) while true do end end)
    m.command("escape",function(c) c:set_editor(string.char(27)) end)
    m.command("big",function(c) c:notify(c.args) end)
    m.command("ok",function(c) c:notify("ok") end)
    m.on("input.required",function(e) while true do end end)
end, teardown=function() while true do end end}`)
	if err := m.Reload([]string{"slow", "demo"}); err == nil || !strings.Contains(err.Error(), "slow") {
		t.Fatal("missing timeout", err)
	}
	for _, name := range []string{"bad", "late", "spin", "escape", "big", "oops"} {
		r, err := m.Run(t.Context(), "demo."+name, strings.Repeat("x", 1025))
		if err == nil || strings.Contains(err.Error(), "secret") || r != (Result{}) {
			t.Fatalf("%s: %+v, %v", name, r, err)
		}
	}
	if r, err := m.Run(t.Context(), "demo.ok", ""); err != nil || r.Notify != "ok" {
		t.Fatalf("VM did not recover: %+v %v", r, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.Run(ctx, "demo.ok", ""); err != context.Canceled {
		t.Fatal(err)
	}
	start := time.Now()
	for range 256 {
		m.Emit("input.required", nil)
	}
	if _, err := m.Run(t.Context(), "demo.ok", ""); err == nil {
		t.Fatal("expected full queue")
	}
	m.Close()
	if time.Since(start) > 2*time.Second {
		t.Fatal("event submission or shutdown blocked")
	}
}

func TestSparseIntegerKeysUseHash(t *testing.T) {
	// Check the cap first: without it the plugin below would allocate ~300 MiB.
	if lua.MaxArrayIndex != maxArrayIndex {
		t.Fatalf("MaxArrayIndex = %d", lua.MaxArrayIndex)
	}
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	write(t, dir, "demo.lua", `return {id="demo",setup=function(m)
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
	if err := m.Reload([]string{"demo"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"1,3,1", "2,3,1"} {
		if r, err := m.Run(t.Context(), "demo.count", ""); err != nil || r.Notify != want {
			t.Fatalf("want %s: %+v %v", want, r, err)
		}
	}
}

func TestConcurrentClose(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "demo.lua", sample)
	m := New(dir, nil)
	ids := []string{"demo"}
	if err := m.Reload(ids); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				m.Emit("turn.completed", nil)
				_, _ = m.Run(t.Context(), "demo.show", "")
				m.Cards()
				m.Commands()
			}
		})
	}
	wg.Go(func() { _ = m.Reload(ids) })
	wg.Go(m.Close)
	wg.Wait()
	if m.Reload(ids) == nil || len(m.Commands())+len(m.Cards()) != 0 {
		t.Fatal("closed manager restarted")
	}
}
