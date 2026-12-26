package plugin

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/plugin/notify"
	"github.com/yaocccc/mogu/internal/require"
)

// Any plugin ID may opt into event bodies per event and post once per such
// callback to a URL it builds itself. Plain subscribers, commands and saved
// functions cannot post, and each VM gets its own copy of the same event.
func TestHTTPPostOnlyFromPayloadCallbacks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir, "config.json", `{"alpha":{"url":"https://hooks.example.com"},"beta":{"url":"https://hooks.example.com"},"observer":{}}`)
	write(t, dir, "alpha.lua", `return {id="alpha", description="Test", onLoad=function(m)
		local base = m.config.url
		local seen, sent, saved = 0, 0, nil
		m.on("turn.completed", function(e)
			if not e.payload then return end -- a turn from before this VM's subscription
			assert(e.event == "turn.completed" and e.backend == "pi" and e.logicalId == "L")
			seen = seen + 1
			local p = e.payload
			local input = p.turn.input
			saved = m.http.post
			if input == "skip" then return end
			local url = base .. "/alpha"
			if input == "http" then url = "http://hooks.example.com/alpha" end
			if input == "local" then url = "https://127.0.0.1/alpha" end
			if input == "relative" then url = "sendMessage" end
			local opts = {json={by="alpha", input=input, id=p.id, ts=p.timestamp, source=p.source.name}}
			if input == "nojson" then opts = {} end
			if m.http.post(url, opts) then
				sent = sent + 1
				if m.http.post(url, opts) then sent = sent + 1 end
			end
			p.turn.input = "alpha" -- must not leak into another plugin's copy
		end, {payload=true})
		m.command("check", function(ctx) ctx:notify(seen .. ":" .. sent) end)
		m.command("late", function(ctx)
			ctx:notify(tostring(saved(base .. "/late", {json={x=1}})))
		end)
		m.command("direct", function(ctx)
			ctx:notify(tostring(m.http.post(base .. "/command", {json={x=1}})))
		end)
	end}`)
	write(t, dir, "beta.lua", `return {id="beta", description="Test", onLoad=function(m)
		m.on("turn.completed", function(e)
			local p = e.payload
			if not p or p.turn.input ~= "send" then return end
			assert(m.http.post(m.config.url .. "/beta", {json={by="beta", input=p.turn.input, id=p.id, ts=p.timestamp}}))
			p.turn.input = "beta"
		end, {payload=true})
	end}`)
	write(t, dir, "observer.lua", `return {id="observer", description="Test", onLoad=function(m)
		local seen = 0
		m.on("turn.completed", function(e)
			-- Metadata only: no body, and the shared API cannot post here.
			assert(e.payload == nil and next(m.config) == nil and type(m.http.post) == "function")
			assert(e.event == "turn.completed" and e.backend == "pi" and e.logicalId == "L")
			assert(m.http.post("https://hooks.example.com/observer", {json={x=1}}) == false)
			seen = seen + 1
		end)
		m.command("check", function(ctx) ctx:notify(tostring(seen)) end)
	end}`)
	m, tg := tgManager(t, dir)
	before := m.NotificationGeneration()
	require.NoError(t, m.Reload([]string{"alpha", "beta", "observer"}))
	gen := m.NotificationGeneration()
	require.That(t, m.NotificationSubscribed(gen, "turn.completed") && !m.NotificationSubscribed(gen, "turn.failed") && !m.NotificationSubscribed(before, ""), "wrong body subscriptions")
	emit := func(gen uint64, input string) {
		m.EmitNotice(gen, notify.Event{
			Event: "turn.completed", Backend: "pi", Session: notify.Session{LogicalID: "L"},
			Turn: &notify.Turn{Input: input, Output: "answer"},
		})
	}
	emit(before, "stale") // turn started before the plugins were enabled
	inputs := []string{"skip", "http", "local", "relative", "nojson", "send"}
	for _, input := range inputs {
		emit(gen, input)
	}
	// These commands run after the callbacks on each VM's job queue.
	run(t, m, "observer.check", "", Result{Notify: "7"})
	run(t, m, "alpha.check", "", Result{Notify: "6:1"})
	// Neither a saved function nor a command may send.
	run(t, m, "alpha.late", "", Result{Notify: "false"})
	run(t, m, "alpha.direct", "", Result{Notify: "false"})
	got := map[string]tgRequest{}
	for range 2 {
		r := tg.next(t)
		by, _ := r.body["by"].(string)
		got[by] = r
	}
	alpha, beta := got["alpha"], got["beta"]
	require.Thatf(t, alpha.url == "https://hooks.example.com/alpha" && beta.url == "https://hooks.example.com/beta" && alpha.body["input"] == "send" && beta.body["input"] == "send" && alpha.body["source"] == "fixture", "expected the Lua-defined requests, got %s %s / %s %s", alpha.url, alpha.raw, beta.url, beta.raw)
	id, _ := alpha.body["id"].(string)
	require.Thatf(t, id != "" && id == beta.body["id"] && alpha.body["ts"] != nil && alpha.body["ts"] == beta.body["ts"], "subscribers saw different events: %s / %s", alpha.raw, beta.raw)
	tg.quiet(t)
}

// Changing one subscriber's target pins its old turns out, but an unchanged
// subscriber of the same event keeps delivering them to its own target.
func TestReloadRetargetsOnlyChangedSubscriber(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, id := range []string{"keep", "moved"} {
		write(t, dir, id+".lua", `return {id="`+id+`", description="Test", onLoad=function(m)
			m.on("turn.completed", function(e)
				if e.payload then m.http.post(m.config.url, {json={by="`+id+`", input=e.payload.turn.input}}) end
			end, {payload=true})
		end}`)
	}
	write(t, dir, "config.json", `{"keep":{"url":"https://keep.example.com/a"},"moved":{"url":"https://old.example.com/a"}}`)
	m, tg := tgManager(t, dir)
	ids := []string{"keep", "moved"}
	require.NoError(t, m.Reload(ids))
	old := m.NotificationGeneration()
	write(t, dir, "config.json", `{"keep":{"url":"https://keep.example.com/a"},"moved":{"url":"https://new.example.com/a"}}`)
	require.NoError(t, m.Reload(ids))
	emit := func(gen uint64, input string) {
		m.EmitNotice(gen, notify.Event{Event: "turn.completed", Turn: &notify.Turn{Input: input}})
	}
	emit(old, "old")
	emit(m.NotificationGeneration(), "current")
	want := map[string]string{
		"keep/old":      "https://keep.example.com/a",
		"keep/current":  "https://keep.example.com/a",
		"moved/current": "https://new.example.com/a",
	}
	for range len(want) {
		r := tg.next(t)
		key := r.body["by"].(string) + "/" + r.body["input"].(string)
		require.Thatf(t, want[key] == r.url, "unexpected delivery %s to %s", key, r.url)
		delete(want, key)
	}
	tg.quiet(t)
}
