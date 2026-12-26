package plugin

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

const withState = `return {id="memo", description="Test", onLoad=function(m)
	local function read() return m.state.read().text or "-" end
	m.command("put", function(c)
		local draft = {text=c.args, list={1,true,{key="value"}}}
		m.state.save(draft)
		draft.text="not saved"
		assert(read()==c.args)
		if c.args=="fail" then error("private") end
		c:notify("saved")
	end)
	m.command("read", function(c)
		local data=m.state.read()
		data.text="not saved"
		c:notify(read())
	end)
	m.on("turn.completed",function(e) m.state.save({text=e.backend}) end)
	m.dashboard.register("note", {title="Note",render=function()
		if read()=="render" then m.state.save({}) end
		return {{kind="text",text=read()}}
	end})
end}`

func TestPluginStateCommit(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	write(t, dir, "memo.lua", withState)
	write(t, dir, "other.lua", strings.Replace(withState, "memo", "other", 1))
	ids := []string{"memo", "other"}
	require.NoError(t, m.Reload(ids))
	path := filepath.Join(dir, stateDirectory, "memo.json")
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatal("onLoad wrote state")
	}
	run(t, m, "memo.put", "中文", Result{Notify: "saved"})
	run(t, m, "other.read", "", Result{Notify: "-"})
	for name, perm := range map[string]os.FileMode{path: 0600, filepath.Dir(path): 0700} {
		st, err := os.Lstat(name)
		require.That(t, err == nil && st.Mode().Perm() == perm)
	}
	require.NoError(t, m.Reload(ids))
	run(t, m, "memo.read", "", Result{Notify: "中文"})
	for _, input := range []string{"fail", "render"} {
		result, err := m.Run(t.Context(), "memo.put", input)
		require.That(t, err != nil && result == (Result{}) && !strings.Contains(err.Error(), "private"))
		run(t, m, "memo.read", "", Result{Notify: "中文"})
	}
	require.That(t, m.Cards()[0].Text == "中文")
	m.emit("turn.completed", map[string]string{"backend": "codex"}, nil)
	run(t, m, "memo.read", "", Result{Notify: "codex"})
	run(t, m, "other.read", "", Result{Notify: "codex"})
	require.NoError(t, m.Reload(nil))
	require.NoError(t, m.Reload(ids))
	run(t, m, "memo.read", "", Result{Notify: "codex"})
	m.Close()
	again := New(dir, nil)
	defer again.Close()
	require.NoError(t, again.Reload(ids))
	run(t, again, "memo.read", "", Result{Notify: "codex"})
	require.NoError(t, os.WriteFile(path, []byte("broken private"), 0600))
	_, err := again.Run(t.Context(), "memo.put", "replacement")
	require.That(t, err != nil && !strings.Contains(err.Error(), "private"))
	require.That(t, again.Reload(ids) != nil, "invalid state accepted")
	run(t, again, "memo.read", "", Result{Notify: "codex"})
	got, err := os.ReadFile(path)
	require.That(t, err == nil && string(got) == "broken private", "corrupt state overwritten")
}

func TestPluginStateLimits(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := `return {id="memo", description="Test", onLoad=function(m)
	m.command("bad",function(c)
		local v = {}
		if c.args=="cycle" then v.self=v
		elseif c.args=="large" then for i=1,17 do v[i]=v[i-1] or "x" end for i=1,17 do v={v,v} end
		elseif c.args=="mixed" then v={1,x=1}
		elseif c.args=="array" then v={1,2}
		elseif c.args=="sparse" then v[2]=true
		elseif c.args=="invalid" then v.x=string.char(255)
		elseif c.args=="function" then v.x=type
		elseif c.args=="nan" then v.x=0/0
		end
		m.state.save(v)
	end)
end}`
	write(t, dir, "memo.lua", src)
	m := New(dir, nil)
	defer m.Close()
	require.NoError(t, m.Reload([]string{"memo"}))
	for _, key := range []string{"cycle", "large", "mixed", "array", "sparse", "invalid", "function", "nan"} {
		_, err := m.Run(t.Context(), "memo.bad", key)
		require.That(t, err != nil, key)
	}
	write(t, dir, "memo.lua", `return {id="memo", description="Test", onLoad=function(m) m.state.save({}) end}`)
	require.That(t, m.Reload([]string{"memo"}) != nil)
	_, err := os.Stat(filepath.Join(dir, stateDirectory))
	require.That(t, os.IsNotExist(err))
}

func TestPluginStateUnsafe(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"link", "dir-link", "perms", "dir-perms", "large", "duplicate", "null", "array", "garbage", "empty"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, "memo.lua", withState)
			d := filepath.Join(dir, stateDirectory)
			if kind == "dir-link" {
				require.NoError(t, os.Symlink(t.TempDir(), d))
			} else {
				require.NoError(t, os.Mkdir(d, 0700))
			}
			path := filepath.Join(d, "memo.json")
			switch kind {
			case "link":
				require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "missing"), path))
			case "dir-perms":
				require.NoError(t, os.Chmod(d, 0755))
			case "perms":
				require.NoError(t, os.WriteFile(path, []byte("{}"), 0644))
			default:
				b := map[string]string{"large": "{}" + strings.Repeat(" ", maxStateBytes), "duplicate": `{"text":"private","text":"bad"}`, "array": "[]", "null": `{"text":null}`, "garbage": "{}{}", "dir-link": "{}"}[kind]
				require.NoError(t, os.WriteFile(path, []byte(b), 0600))
			}
			m := New(dir, nil)
			defer m.Close()
			err := m.Reload([]string{"memo"})
			require.That(t, err != nil && !strings.Contains(err.Error(), "private"), kind)
		})
	}
}

func TestPluginStateReloadRace(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir, "memo.lua", `return {id="memo", description="Test", onLoad=function(m)
		m.command("add",function(c)
			local n=(m.state.read().n or 0)+1
			m.state.save({n=n})
			c:notify(tostring(n))
		end)
		m.command("show",function(c) c:notify(tostring(m.state.read().n or 0)) end)
	end}`)
	m := New(dir, nil)
	defer m.Close()
	ids := []string{"memo"}
	require.NoError(t, m.Reload(ids))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 20 {
			if err := m.Reload(ids); err != nil {
				t.Error(err)
				return
			}
		}
	})
	ok := 0
	for range 40 {
		if _, err := m.Run(ctx, "memo.add", ""); err == nil {
			ok++
		}
	}
	wg.Wait()
	require.NoError(t, ctx.Err())
	require.NoError(t, m.Reload(ids))
	r, err := m.Run(ctx, "memo.show", "")
	require.NoError(t, err)
	n, err := strconv.Atoi(r.Notify)
	require.That(t, err == nil && n >= ok && n <= 40, n, ok)
}

func TestPluginStateRejectedOpen(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir, "memo.lua", `return {id="memo", description="Test", onLoad=function(m)
		m.command("put",function(c)
			local n=(m.state.read().n or 0)+1
			m.state.save({n=n})
			c:notify("discard")
			if c.args=="legacy" then c:panel({title="private"}) end
			local view={kind="modal",title="ok",blocks={{kind="text",text="body"}}}
			if c.args=="bad-last" then c:open(view) end
			if c.args~="" then view.kind="bad" end
			c:open(view)
		end)
		m.bind("header.ctx_stat",{command="put"})
		m.command("show",function(c) c:notify(tostring(m.state.read().n or 0)) end)
		m.dashboard.register("n",{title="N",render=function() return {{kind="line",text=tostring(m.state.read().n or 0)}} end})
	end}`)
	newManager := func() *Manager {
		m := New(dir, nil)
		require.NoError(t, m.Reload([]string{"memo"}))
		return m
	}
	m := newManager()
	defer m.Close()
	put := func(m *Manager) {
		t.Helper()
		_, bindings := m.Registry()
		b := bindings["header.ctx_stat"]
		r, err := m.RunCommand(t.Context(), b.Command, "", b.ID, nil)
		require.That(t, err == nil && r.Open != "" && r.Notify == "discard", r, err)
	}
	put(m)
	for _, args := range []string{"bad", "bad-last", "legacy"} {
		r, err := m.Run(t.Context(), "memo.put", args)
		require.That(t, err != nil && r == (Result{}), args, r, err)
		if args == "legacy" {
			require.That(t, err == errLua, err)
		}
		run(t, m, "memo.show", "", Result{Notify: "1"})
		require.That(t, card(t, m) == "1", args)
	}
	m.Close()
	again := newManager()
	defer again.Close()
	run(t, again, "memo.show", "", Result{Notify: "1"})
	put(again)
	run(t, again, "memo.show", "", Result{Notify: "2"})
	require.That(t, card(t, again) == "2")
}

func TestPluginStateCommitDeduplicatesReadSave(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	write(t, dir, "memo.lua", `return {id="memo",description="Test",onLoad=function(m)
		m.command("noop",function() m.state.save(m.state.read()) end)
	end}`)
	stateDir := filepath.Join(dir, stateDirectory)
	require.NoError(t, os.Mkdir(stateDir, 0700))
	path := filepath.Join(stateDir, "memo.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"a":1,"b":2,"c":3,"d":4,"e":5,"nested":{"w":1,"x":2,"y":3,"z":4}}`), 0600))
	require.NoError(t, m.Reload([]string{"memo"}))
	before, err := os.Lstat(path)
	require.NoError(t, err)
	for range 20 {
		run(t, m, "memo.noop", "", Result{})
	}
	after, err := os.Lstat(path)
	require.That(t, err == nil && os.SameFile(before, after), "unchanged read-then-save rewrote state file", err)
}
