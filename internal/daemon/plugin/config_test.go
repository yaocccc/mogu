package plugin

import (
	"strings"
	"testing"
)

func TestSharedPluginConfig(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "one.lua", `return {id="one", setup=function(m)
		local c = m.config
		assert(c.two == nil and c.secret == nil and c.tgNotify == nil and c.tg_token == nil)
		if c.items then
			assert(c.items[1].flag == false and c.items[2] == 2.5 and c.enabled == true)
		end
		m.command("show", function(ctx) ctx:notify(c.label or "default") end)
	end}`)
	write(t, dir, "two.lua", `return {id="two", setup=function(m)
		assert(m.config.label == nil and m.config.one == nil and m.config.tgNotify == nil)
		m.command("show", function(ctx) ctx:notify(m.config.secret or "empty") end)
	end}`)
	write(t, dir, "tgNotify.lua", `return {id="tgNotify", setup=function(m)
		assert(next(m.config) == nil)
		m.on("turn.completed", function() end)
	end}`)
	m, _ := tgManager(t, dir)
	if err := m.Reload([]string{"one"}); err != nil {
		t.Fatal(err)
	}
	run(t, m, "one.show", "", Result{Notify: "default"})
	write(t, dir, "config.json", `{
		"one":{"label":"first","enabled":true,"items":[{"flag":false},2.5]},
		"two":{"secret":"second"},"tgNotify":{"tg_token":"123:fake","tg_chat":42}
	}`)
	if err := m.SetEnabled("two", true, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	run(t, m, "two.show", "", Result{Notify: "second"})
	run(t, m, "one.show", "", Result{Notify: "default"}) // unrelated VM is not reloaded
	ids := []string{"one", "two", TGNotifyID}
	if err := m.Reload(ids); err != nil {
		t.Fatal(err)
	}
	run(t, m, "one.show", "", Result{Notify: "first"})
	if m.NotificationGeneration() == 0 {
		t.Fatal("valid Telegram section not applied")
	}
	write(t, dir, "config.json", `{"one":null,"tgNotify":{"tg_token":"123:fake","tg_chat":42}}`)
	if m.Reload(ids) == nil || m.NotificationGeneration() != 0 {
		t.Fatal("malformed snapshot left old Telegram delivery active")
	}
	run(t, m, "one.show", "", Result{Notify: "first"})
	write(t, dir, "config.json", `{"one":{"label":"updated"}}`)
	if err := m.Reload(ids); err != nil {
		t.Fatal(err)
	}
	run(t, m, "one.show", "", Result{Notify: "updated"})
	run(t, m, "two.show", "", Result{Notify: "empty"})
}

func TestInvalidSharedPluginConfig(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "demo.lua", sample)
	m := New(dir, nil)
	defer m.Close()
	ids := []string{"demo"}
	if err := m.Reload(ids); err != nil {
		t.Fatal(err)
	}
	run(t, m, "demo.add", "", Result{})
	for _, raw := range []string{
		`[]`, `null`, ``, `{} {}`, `{"demo":false}`, `{"demo":[]}`, `{"bad.id":{}}`,
		`{"demo":{},"demo":{}}`, `{"demo":{"inner":[{"x":"SECRET","\u0078":1}]}}`,
		`{"demo":{"inner":[null]}}`, `{"demo":{"x":1e999}}`, `{"tgNotify":{"tg_token":"SECRET"}}`,
	} {
		write(t, dir, "config.json", raw)
		if err := m.Reload(ids); err == nil || strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), dir) {
			t.Fatalf("malformed config accepted or exposed: %v", err)
		}
		run(t, m, "demo.show", "", Result{Notify: "1", Editor: "draft "})
	}
	if err := m.SetEnabled("demo", false, func() error { return nil }); err != nil || len(m.IDs()) != 0 {
		t.Fatal("bad config prevented disable", err)
	}
	if err := m.SetEnabled("demo", true, func() error { t.Fatal("committed invalid config"); return nil }); err == nil {
		t.Fatal("bad config accepted on enable")
	}
}
