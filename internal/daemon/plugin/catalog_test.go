package plugin

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestPluginCatalog(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	check := func(configured []string, want ...Info) {
		t.Helper()
		list, err := m.List(configured)
		require.Thatf(t, err == nil && slices.EqualFunc(list, want, func(a, b Info) bool { return reflect.DeepEqual(a, b) }), "list: %+v, %v; want %+v", list, err, want)
	}
	missing := Info{ID: "absent", Name: "absent", Enabled: true}
	check(nil)
	check([]string{"absent"}, missing)
	path := write(t, dir, "demo.lua", sample)
	require.NoError(t, m.Reload([]string{"demo"}))
	require.NoError(t, os.Remove(path))
	// A broken chunk is still discoverable, but comments aren't metadata.
	write(t, dir, "abc/init.lua", "-- @name secret\n-- @description secret\ninvalid lua!")
	write(t, dir, "z.lua", strings.Replace(sample, `"demo"`, `"z"`, 1))
	write(t, dir, "ignored.txt", `return {id="ignored", description="Test"}`)
	write(t, dir, "NotValid.lua", sample)
	write(t, dir, "ambiguous/init.lua", sample)
	write(t, dir, "ambiguous.lua", sample)
	write(t, dir, "large.lua", strings.Repeat("a", maxSource+1))
	check([]string{"absent", "abc"},
		Info{ID: "abc", Name: "abc", Enabled: true, Available: true}, missing,
		Info{ID: "demo", Name: "demo", Description: "Test", Active: true},
		Info{ID: "z", Name: "z", Description: "Test", Available: true})
	require.That(t, slices.Equal(m.IDs(), []string{"demo"}), "discovery changed live plugins")
	_, err := m.List([]string{"../bad"})
	require.That(t, err != nil, "accepted invalid plugin ID")
}

func TestCamelCaseIDs(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"taskList", "task", "devFlow", "a", "x_Y-9"} {
		err := ValidateIDs([]string{id})
		require.Thatf(t, err == nil, "%s: %v", id, err)
	}
	for _, id := range []string{"TaskList", "9a", "task.list", "task list", strings.Repeat("a", 33)} {
		require.Thatf(t, ValidateIDs([]string{id}) != nil, "accepted %q", id)
	}
	m, dir := newTestManager(t)
	write(t, dir, "camelCase.lua", `return {id="camelCase",description="Test", onLoad=function(m)
		m.command("Go",function(c) c:notify("ok") end)
		m.dashboard.register("Card",{title="T",render=function() return {{kind="text",text="x"}} end})
	end}`)
	require.That(t, m.Reload([]string{"camelCase"}) != nil, "accepted uppercase card name")
	write(t, dir, "camelCase.lua", `return {id="camelCase",description="Test", onLoad=function(m)
		m.command("Go",function(c) c:notify("ok") end)
		m.dashboard.register("card",{title="T",render=function() return {{kind="text",text="x"}} end})
	end}`)
	require.NoError(t, m.Reload([]string{"camelCase"}))
	run(t, m, "camelCase.Go", "", Result{Notify: "ok"})
	c := m.Cards()
	require.Thatf(t, len(c) == 1 && c[0].ID == "camelCase.card", "cards %+v", c)
}

func TestCatalogDiscoveryBound(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	for i := range maxDiscoveryEntries + 1 {
		write(t, dir, fmt.Sprintf("p%d.lua", i), fmt.Sprintf(`return {id="p%d", description="Test"}`, i))
	}
	list, err := m.List([]string{"missing"})
	require.Thatf(t, err == nil && len(list) == maxDiscoveryEntries+1 && list[0].ID == "missing" && list[0].Enabled, "catalog has %d entries: %v", len(list), err)
}

func TestCatalogMetadataLimits(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	ids := []string{"demo"}
	bad := []string{"", "  ", "\xff", "a\x1b[31m", "a\tb", "a\nb", "a\u202eb", strings.Repeat("x", 513)}
	for key, values := range map[string][]string{
		"name":          append(slices.Clone(bad), strings.Repeat("x", 97)),
		"description":   bad,
		"descriptionZh": bad,
		"version":       {"bad", "v 2", "0\x1b[31m", strings.Repeat("2", 49)},
	} {
		for _, value := range values {
			fields := key + "=[[" + value + "]]"
			if key != "description" {
				fields += `,description="Test"`
			}
			write(t, dir, "demo.lua", `return {id="demo",`+fields+`}`)
			require.Thatf(t, m.Reload(ids) != nil, "accepted %s: %q", key, value)
			list, err := m.List(nil)
			require.Thatf(t, err == nil && len(list) == 1 && reflect.DeepEqual(list[0], Info{ID: "demo", Name: "demo", Available: true}), "invalid metadata: %+v, %v", list, err)
		}
	}
	write(t, dir, "demo.lua", `return {id="demo",name="`+strings.Repeat("x", 96)+`",description="`+strings.Repeat("d", 512)+`"}`)
	require.NoError(t, m.Reload(ids))
	list, err := m.List(ids)
	require.That(t, err == nil && len(list) == 1 && len(list[0].Name) == 96 && len(list[0].Description) == 512, "metadata bounds", list, err)
}

func TestCatalogRestrictedTopLevel(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	write(t, dir, "config.json", `{"demo":{"secret":"SECRET"}}`)
	for _, expr := range []string{
		`mogu.config.secret`, `os.getenv("HOME")`, `string.rep("x", 2)`, `math.random()`, `print("SECRET")`, `error("SECRET")`,
		`{[60000] = 1}`, `s .. s`, `(function() return 1 end)()`,
	} {
		write(t, dir, "demo.lua", `-- @name SECRET
			local s = "x"
			local value = `+expr+`
			return {id="demo", description="SECRET"}`)
		list, err := m.List(nil)
		require.That(t, err == nil && reflect.DeepEqual(list, []Info{{ID: "demo", Name: "demo", Available: true}}), "unsafe top level", list, err)
	}
}

func TestCatalogBoundedTopLevel(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	for i := range 64 {
		write(t, dir, fmt.Sprintf("p%d.lua", i), `while true do end`)
	}
	start := time.Now()
	list, err := m.List(nil)
	require.That(t, err == nil && len(list) == 64 && time.Since(start) < time.Second, "unbounded listing", len(list), err)
}

func TestCatalogUnsafePaths(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	plugins := filepath.Join(dir, "plugins")
	unsafe := write(t, dir, "unsafe.lua", `return {id="unsafe", description="private"}`)
	require.NoError(t, os.Chmod(unsafe, 0666))
	external := write(t, t.TempDir(), "private/init.lua", `return {id="link", description="SECRET"}`)
	for name, target := range map[string]string{"file.lua": external, "link": filepath.Dir(external)} {
		if err := os.Symlink(target, filepath.Join(plugins, name)); err != nil {
			t.Skip(err)
		}
	}
	for _, id := range []string{"file", "link", "unsafe"} {
		list, err := m.List([]string{id})
		require.Thatf(t, err == nil && reflect.DeepEqual(list, []Info{{ID: id, Name: id, Enabled: true}}), "unsafe source exposed: %+v, %v", list, err)
	}
	require.NoError(t, os.RemoveAll(plugins))
	require.NoError(t, os.Symlink(filepath.Dir(filepath.Dir(external)), plugins))
	list, err := m.List(nil)
	require.Thatf(t, err == nil && len(list) == 0, "symlinked plugin root: %+v, %v", list, err)
}

func TestSetEnabledTransaction(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	write(t, dir, "demo.lua", sample)
	require.NoError(t, m.Reload([]string{"demo"}))
	_, err := m.Run(t.Context(), "demo.add", "")
	require.NoError(t, err)
	write(t, dir, "broken.lua", `error("SECRET")`)
	for _, id := range []string{"../demo", "missing", "broken"} {
		err := m.SetEnabled(id, true, func() error { t.Fatal("committed bad source"); return nil })
		require.That(t, err != nil && !strings.Contains(err.Error(), dir) && !strings.Contains(err.Error(), "SECRET"), id, err)
	}
	path := write(t, dir, "other/init.lua", strings.Replace(sample, `"demo"`, `"other"`, 1))
	fail := func() error { return errors.New("SECRET") }
	if err := m.SetEnabled("other", true, fail); err == nil || strings.Contains(err.Error(), "SECRET") || len(m.IDs()) != 1 {
		t.Fatal("failed save published or leaked an error", err, m.IDs())
	}
	commits := 0
	commit := func() error {
		commits++
		require.That(t, !(commits == 1 && !slices.Equal(m.IDs(), []string{"demo"})), "published before commit")
		return nil
	}
	require.NoError(t, m.SetEnabled("other", true, commit))
	require.NoError(t, os.Remove(path))
	if err := m.SetEnabled("other", false, fail); err == nil || len(m.IDs()) != 2 {
		t.Fatal("failed save unloaded plugin", err, m.IDs())
	}
	for _, enabled := range []bool{true, false, false} {
		require.NoError(t, m.SetEnabled("other", enabled, commit))
	}
	if commits != 4 || !slices.Equal(m.IDs(), []string{"demo"}) {
		t.Fatal(commits, m.IDs())
	}
	got, err := m.Run(t.Context(), "demo.show", "")
	require.That(t, err == nil && got.Notify == "1", "unrelated VM reset", got, err)
}

func TestSetEnabledLimit(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	for i := range 17 {
		id := fmt.Sprintf("demo%d", i)
		write(t, dir, id+".lua", `return {id="`+id+`",description="Test"}`)
		committed := false
		err := m.SetEnabled(id, true, func() error { committed = true; return nil })
		require.That(t, (err == nil) == (i < 16) && committed == (i < 16), id, err, committed)
	}
}

func TestPluginRunningAndSourceMetadata(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	ids := []string{"demo", "other"}
	write(t, dir, "other.lua", strings.Replace(sample, `"demo"`, `"other"`, 1))
	write(t, dir, "demo.lua", `return {id="demo", name="Old", description="original", version="1.0"}`)
	require.NoError(t, m.Reload(ids))
	_, err := m.Run(t.Context(), "other.add", "")
	require.NoError(t, err)
	get := func() Info {
		t.Helper()
		list, err := m.List(ids)
		require.Thatf(t, err == nil && len(list) == 2 && list[0].Active && list[0].Available, "missing loaded plugin: %v %v", list, err)
		return list[0]
	}
	a := get()
	require.That(t, a.Version == "1.0" && a.ActiveVersion == "1.0" && !a.SourceChanged && !a.ConfigChanged && a.LoadError == "", a)

	write(t, dir, "demo.lua", `return {id="demo", name="New", description="replacement", version="1.0"}`)
	a = get()
	require.That(t, a.Name == "Old" && a.SourceChanged && a.Description == "original", "same-version replacement advertised before reload", a)
	write(t, dir, "demo.lua", "-- @version 2.0\n-- @name New\ninvalid SECRET !")
	require.That(t, m.ReloadOne("demo") != nil, "invalid replacement accepted")
	a = get()
	require.That(t, a.Name == "Old" && a.Version == "" && a.ActiveVersion == "1.0" && a.LoadError == "compile", a)
	write(t, dir, "demo.lua", `return {id="demo", name="New", description="replacement", version="2.0"}`)
	write(t, dir, "config.json", `{"demo":{"key":"SECRET"}}`)
	require.That(t, get().ConfigChanged, "private config change not detected")
	require.NoError(t, m.ReloadOne("demo"))
	a = get()
	require.That(t, a.Name == "New" && a.Version == "2.0" && a.ActiveVersion == "2.0" && !a.SourceChanged && !a.ConfigChanged && a.LoadError == "", a)
	r, err := m.Run(t.Context(), "other.show", "")
	require.That(t, err == nil && r.Notify == "1", "reset another plugin", err, r)
	write(t, dir, "demo.lua", `return {id="demo", description="Test", version="3.0", onLoad=function() error('SECRET') end}`)
	require.That(t, m.Reload(ids) != nil && get().LoadError == "setup" && get().Version == "3.0" && get().ActiveVersion == "2.0", "failed reload not reflected in the catalog")
}

func TestCatalogReturnTable(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	write(t, dir, "demo/init.lua", `-- @version 9
		-- @name wrong
		local title = "名称"
		local entities = {[38] = "&amp;"}
		local function fail() error("SECRET") end
		return {id="demo", name=title, description="Hello " .. "world!", descriptionZh="你好！", version="0.4.1",
			onLoad=fail, onUnload=function() while true do end end}`)
	list, err := m.List(nil)
	want := Info{ID: "demo", Name: "名称", Description: "Hello world!", DescriptionZh: "你好！", Version: "0.4.1", Available: true}
	require.That(t, err == nil && reflect.DeepEqual(list, []Info{want}) && len(m.IDs()) == 0, "disabled metadata", list, err)
	err = m.Reload([]string{"demo"})
	require.That(t, err != nil && strings.Contains(err.Error(), "onLoad") && !strings.Contains(err.Error(), "SECRET"), err)
}
