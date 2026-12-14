package plugin

import (
	"strings"
	"testing"
)

// relayScript is a Telegram-style notifier under any ID: it validates only
// its own config group in Lua, builds the URL itself and subscribes to event
// bodies only when configured. The host knows nothing about these fields.
func relayScript(id string) string {
	return `return {id="` + id + `", setup=function(m)
		local c = m.config
		assert(c.one == nil and c.label == nil and c.secret == nil)
		m.command("chat", function(ctx) ctx:notify(tostring(c.tg_chat)) end)
		if c.tg_token == nil and c.tg_chat == nil then return end
		local t = c.tg_token
		assert(type(t) == "string" and #t > 2 and t:byte(1) >= 48 and t:byte(1) <= 57 and type(c.tg_chat) == "string", "invalid settings")
		local url = "https://api.telegram.org/bot" .. t .. "/sendMessage"
		m.on("turn.completed", function(e)
			if e.payload then m.http.post(url, {json={chat_id=c.tg_chat, text="test"}}) end
		end, {payload=true})
	end}`
}

func TestSharedPluginConfig(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "one.lua", `return {id="one", setup=function(m)
		local c = m.config
		assert(c.two == nil and c.secret == nil and c.tgNotify == nil and c.tg_token == nil and c.notifier == nil)
		if c.items then
			assert(c.items[1].flag == false and c.items[2] == 2.5 and c.enabled == true)
		end
		m.command("show", function(ctx) ctx:notify(c.label or "default") end)
	end}`)
	write(t, dir, "two.lua", `return {id="two", setup=function(m)
		assert(m.config.label == nil and m.config.one == nil and m.config.tgNotify == nil)
		m.command("show", function(ctx) ctx:notify(m.config.secret or "empty") end)
	end}`)
	write(t, dir, "notifier.lua", relayScript("notifier"))
	m, _ := tgManager(t, dir)
	if err := m.Reload([]string{"one"}); err != nil {
		t.Fatal(err)
	}
	run(t, m, "one.show", "", Result{Notify: "default"})
	// A broken group of a plugin that is not enabled is just data: it blocks nobody.
	write(t, dir, "config.json", `{
		"one":{"label":"first","enabled":true,"items":[{"flag":false},2.5]},
		"two":{"secret":"second"},"notifier":{"tg_token":"123:fake","tg_chat":"42"},
		"tgNotify":{"tg_token":"SECRET"}
	}`)
	if err := m.SetEnabled("two", true, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	run(t, m, "two.show", "", Result{Notify: "second"})
	run(t, m, "one.show", "", Result{Notify: "default"}) // unrelated VM is not reloaded
	ids := []string{"one", "two", "notifier"}
	if err := m.Reload(ids); err != nil {
		t.Fatal(err)
	}
	run(t, m, "one.show", "", Result{Notify: "first"})
	run(t, m, "notifier.chat", "", Result{Notify: "42"}) // its own group, unfiltered
	gen := m.NotificationGeneration()
	if !m.NotificationSubscribed(gen, "turn.completed") {
		t.Fatal("configured notifier did not subscribe")
	}
	// An invalid file keeps the VMs but withdraws every body subscription.
	write(t, dir, "config.json", `{"one":null,"notifier":{"tg_token":"123:fake","tg_chat":"42"}}`)
	if m.Reload(ids) == nil || m.NotificationSubscribed(gen, "") || m.NotificationSubscribed(m.NotificationGeneration(), "") {
		t.Fatal("malformed snapshot left old delivery active")
	}
	run(t, m, "one.show", "", Result{Notify: "first"})
	// Restore, then break only the notifier's own group: the others still update,
	// and the old delivery is withdrawn because its group changed.
	write(t, dir, "config.json", `{"one":{"label":"first"},"notifier":{"tg_token":"123:fake","tg_chat":"42"}}`)
	if err := m.Reload(ids); err != nil {
		t.Fatal(err)
	}
	gen = m.NotificationGeneration()
	write(t, dir, "config.json", `{"one":{"label":"again"},"two":{"secret":"kept"},"notifier":{"tg_token":"SECRET/x","tg_chat":"42"}}`)
	err := m.Reload(ids)
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("invalid notifier group accepted or exposed: %v", err)
	}
	if m.NotificationSubscribed(gen, "") || m.NotificationSubscribed(m.NotificationGeneration(), "") {
		t.Fatal("changed group kept the old delivery")
	}
	run(t, m, "one.show", "", Result{Notify: "again"})
	run(t, m, "two.show", "", Result{Notify: "kept"})
	write(t, dir, "config.json", `{"one":{"label":"updated"}}`)
	if err := m.Reload(ids); err != nil {
		t.Fatal(err)
	}
	run(t, m, "one.show", "", Result{Notify: "updated"})
	run(t, m, "two.show", "", Result{Notify: "empty"})
	run(t, m, "notifier.chat", "", Result{Notify: "nil"})
	if m.NotificationSubscribed(m.NotificationGeneration(), "") {
		t.Fatal("unconfigured notifier subscribed")
	}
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
		`{"demo":{"inner":[null]}}`, `{"demo":{"x":1e999}}`, `{"tgNotify":{"tg_token":"SECRET"}} {}`,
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
