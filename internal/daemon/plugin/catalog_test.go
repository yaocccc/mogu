package plugin

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPluginCatalog(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	check := func(configured []string, want ...Info) {
		t.Helper()
		list, err := m.List(configured)
		if err != nil || !slices.Equal(list, want) {
			t.Fatalf("list: %+v, %v; want %+v", list, err, want)
		}
	}
	missing := Info{ID: "absent", Name: "absent", Enabled: true}
	check(nil)
	check([]string{"absent"}, missing)
	path := write(t, dir, "demo.lua", sample)
	if err := m.Reload([]string{"demo"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	// A broken chunk is still discoverable. Neither it nor the valid plugin
	// below should be compiled, executed or registered during discovery.
	write(t, dir, "abc/init.lua", "-- license\r\n\r\n  -- @name 名称  \r\n-- @description\tHello world!\n-- @descriptionZh 你好！\ninvalid lua!\n-- @name late")
	write(t, dir, "z.lua", strings.Replace(sample, `"demo"`, `"z"`, 1))
	write(t, dir, "ignored.txt", "-- @name nope")
	write(t, dir, "NotValid.lua", sample)
	write(t, dir, "ambiguous/init.lua", sample)
	write(t, dir, "ambiguous.lua", sample)
	write(t, dir, "large.lua", strings.Repeat("a", maxSource+1))
	check([]string{"absent", "abc"},
		Info{ID: "abc", Name: "名称", Description: "Hello world!", DescriptionZh: "你好！", Enabled: true, Available: true}, missing,
		Info{ID: "demo", Name: "demo", Active: true},
		Info{ID: "z", Name: "z", Available: true})
	if !slices.Equal(m.IDs(), []string{"demo"}) {
		t.Fatal("discovery changed live plugins")
	}
	if _, err := m.List([]string{"../bad"}); err == nil {
		t.Fatal("accepted invalid plugin ID")
	}
}

func TestCatalogDiscoveryBound(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	for i := range maxDiscoveryEntries + 1 {
		write(t, dir, fmt.Sprintf("p%d.lua", i), "-- @name Plugin")
	}
	list, err := m.List([]string{"missing"})
	if err != nil || len(list) != maxDiscoveryEntries+1 || list[0].ID != "missing" || !list[0].Enabled {
		t.Fatalf("catalog has %d entries: %v", len(list), err)
	}
}

func TestCatalogMetadataLimits(t *testing.T) {
	for _, bad := range []string{"\xff", "a\x1b[31m", "a\tb", "a\u202eb", strings.Repeat("x", 513)} {
		i := Info{Name: "fallback"}
		i.metadata([]byte("-- @name " + bad + "\n-- @description " + bad + "\n-- @descriptionZh " + bad + "\nreturn {}\n-- @name not metadata"))
		if i.Name != "fallback" || i.Description != "" || i.DescriptionZh != "" {
			t.Fatalf("invalid metadata: %+v", i)
		}
	}
	i := Info{Name: "fallback"}
	i.metadata([]byte("-- @name " + strings.Repeat("x", 97) + "\n-- @description " + strings.Repeat("d", 512)))
	if i.Name != "fallback" || len(i.Description) != 512 {
		t.Fatalf("metadata bounds: %+v", i)
	}
}

func TestCatalogUnsafePaths(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	plugins := filepath.Join(dir, "plugins")
	unsafe := write(t, dir, "unsafe.lua", "-- @name private")
	if err := os.Chmod(unsafe, 0666); err != nil {
		t.Fatal(err)
	}
	external := write(t, t.TempDir(), "private/init.lua", "-- @description SECRET")
	for name, target := range map[string]string{"file.lua": external, "link": filepath.Dir(external)} {
		if err := os.Symlink(target, filepath.Join(plugins, name)); err != nil {
			t.Skip(err)
		}
	}
	for _, id := range []string{"file", "link", "unsafe"} {
		list, err := m.List([]string{id})
		if err != nil || !slices.Equal(list, []Info{{ID: id, Name: id, Enabled: true}}) {
			t.Fatalf("unsafe source exposed: %+v, %v", list, err)
		}
	}
	if err := os.RemoveAll(plugins); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(filepath.Dir(external)), plugins); err != nil {
		t.Fatal(err)
	}
	if list, err := m.List(nil); err != nil || len(list) != 0 {
		t.Fatalf("symlinked plugin root: %+v, %v", list, err)
	}
}

func TestSetEnabledTransaction(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	write(t, dir, "demo.lua", sample)
	if err := m.Reload([]string{"demo"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Run(t.Context(), "demo.add", ""); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "broken.lua", `error("SECRET")`)
	for _, id := range []string{"../demo", "missing", "broken"} {
		err := m.SetEnabled(id, true, func() error { t.Fatal("committed bad source"); return nil })
		if err == nil || strings.Contains(err.Error(), dir) || strings.Contains(err.Error(), "SECRET") {
			t.Fatal(id, err)
		}
	}
	path := write(t, dir, "other/init.lua", strings.Replace(sample, `"demo"`, `"other"`, 1))
	fail := func() error { return errors.New("SECRET") }
	if err := m.SetEnabled("other", true, fail); err == nil || strings.Contains(err.Error(), "SECRET") || len(m.IDs()) != 1 {
		t.Fatal("failed save published or leaked an error", err, m.IDs())
	}
	commits := 0
	commit := func() error {
		commits++
		if commits == 1 && !slices.Equal(m.IDs(), []string{"demo"}) {
			t.Fatal("published before commit")
		}
		return nil
	}
	if err := m.SetEnabled("other", true, commit); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnabled("other", false, fail); err == nil || len(m.IDs()) != 2 {
		t.Fatal("failed save unloaded plugin", err, m.IDs())
	}
	for _, enabled := range []bool{true, false, false} {
		if err := m.SetEnabled("other", enabled, commit); err != nil {
			t.Fatal(err)
		}
	}
	if commits != 4 || !slices.Equal(m.IDs(), []string{"demo"}) {
		t.Fatal(commits, m.IDs())
	}
	if got, err := m.Run(t.Context(), "demo.show", ""); err != nil || got.Notify != "1" {
		t.Fatal("unrelated VM reset", got, err)
	}
}

func TestSetEnabledLimit(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	for i := range 17 {
		id := fmt.Sprintf("demo%d", i)
		write(t, dir, id+".lua", `return {id="`+id+`",setup=function() end}`)
		committed := false
		err := m.SetEnabled(id, true, func() error { committed = true; return nil })
		if (err == nil) != (i < 16) || committed != (i < 16) {
			t.Fatal(id, err, committed)
		}
	}
}

func TestPluginRunningAndSourceMetadata(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	ids := []string{"demo", "other"}
	write(t, dir, "other.lua", strings.Replace(sample, `"demo"`, `"other"`, 1))
	write(t, dir, "demo.lua", "-- @name Old\n-- @description original\n-- @version 1.0\n"+sample)
	if err := m.Reload(ids); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Run(t.Context(), "other.add", ""); err != nil {
		t.Fatal(err)
	}
	get := func() Info {
		t.Helper()
		list, err := m.List(ids)
		if err != nil || len(list) != 2 || !list[0].Active || !list[0].Available {
			t.Fatalf("missing loaded plugin: %v %v", list, err)
		}
		return list[0]
	}
	if a := get(); a.Version != "1.0" || a.ActiveVersion != "1.0" || a.SourceChanged || a.ConfigChanged || a.LoadError != "" {
		t.Fatal(a)
	}

	write(t, dir, "demo.lua", "-- @version 1.0\n-- @name New\n"+sample)
	if a := get(); a.Name != "Old" || !a.SourceChanged || a.Description != "original" {
		t.Fatal("same-version replacement advertised before reload", a)
	}
	write(t, dir, "demo.lua", "-- @version 2.0\n-- @name New\ninvalid SECRET !")
	if err := m.ReloadOne("demo"); err == nil {
		t.Fatal("invalid replacement accepted")
	}
	if a := get(); a.Name != "Old" || a.Version != "2.0" || a.ActiveVersion != "1.0" || a.LoadError != "compile" {
		t.Fatal(a)
	}
	write(t, dir, "demo.lua", "-- @version 2.0\n-- @name New\n"+sample)
	write(t, dir, "config.json", `{"demo":{"key":"SECRET"}}`)
	if !get().ConfigChanged {
		t.Fatal("private config change not detected")
	}
	if err := m.ReloadOne("demo"); err != nil {
		t.Fatal(err)
	}
	if a := get(); a.Name != "New" || a.Version != "2.0" || a.ActiveVersion != "2.0" || a.SourceChanged || a.ConfigChanged || a.LoadError != "" {
		t.Fatal(a)
	}
	if r, err := m.Run(t.Context(), "other.show", ""); err != nil || r.Notify != "1" {
		t.Fatal("reset another plugin", err, r)
	}
	write(t, dir, "demo.lua", "-- @version 3.0\nreturn {id='demo',setup=function() error('SECRET') end}")
	if err := m.Reload(ids); err == nil || get().LoadError != "setup" || get().ActiveVersion != "2.0" {
		t.Fatal("failed reload not reflected in the catalog")
	}
}

func TestPluginLegacyVersion(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	write(t, dir, "demo.lua", `return {id="demo", version="0.4.1", setup=function() end}`)
	list, err := m.List(nil)
	if err != nil || len(list) != 1 || list[0].Version != "" || list[0].ActiveVersion != "" {
		t.Fatal("ran an inactive plugin", list, err)
	}
	if err := m.Reload([]string{"demo"}); err != nil {
		t.Fatal(err)
	}
	list, err = m.List([]string{"demo"})
	if err != nil || list[0].Version != "0.4.1" || list[0].ActiveVersion != "0.4.1" {
		t.Fatal("legacy version missing", list, err)
	}
	for _, bad := range []string{"bad", "v 2", "0\x1b[31m", strings.Repeat("2", 49)} {
		var info Info
		info.metadata([]byte("-- @version " + bad))
		if info.Version != "" {
			t.Fatal("unsafe version", info.Version)
		}
	}
}
