package plugin

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/plugin/notify"
)

// Only a configured tgNotify callback may send, once, to its own chat; other
// plugins and commands never see the payload, the chat, the token or mogu.http.
func TestTGNotifyLuaControlsPOST(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "config.json", `{"observer":{},"tgNotify":`+tgTarget+`}`)
	write(t, dir, "tgNotify.lua", `return {id="tgNotify", setup=function(m)
		local seen, sent = 0, 0
		local post, chat
		m.on("turn.completed", function(e)
			if not e.payload then return end
			assert(m.config.tg_token == nil and m.config.url == nil and e.payload.source.name == "fixture")
			seen = seen + 1
			local input = e.payload.turn.input
			if input == "skip" then return end
			post, chat = m.http.post, m.config.tg_chat
			local method, to = "sendMessage", chat
			if input == "method" then method = "getUpdates" end
			if input == "url" then method = "https://example.invalid/x" end
			if input == "chat" then to = "42" end
			local opts = {json={chat_id=to, text=input .. ":" .. e.payload.turn.output}}
			if post(method, opts) then
				sent = sent + 1
				if post(method, opts) then sent = sent + 1 end
			end
		end)
		m.command("check", function(ctx)
			ctx:notify(tostring(seen) .. ":" .. tostring(sent))
		end)
		m.command("late", function(ctx)
			ctx:notify(tostring(post("sendMessage", {json={chat_id=chat, text="late"}})))
		end)
	end}`)
	write(t, dir, "observer.lua", `return {id="observer", setup=function(m)
		local seen = 0
		m.on("turn.completed", function(e)
			-- Its own (empty) group only: no Telegram chat, token or HTTP.
			assert(m.http == nil and next(m.config) == nil and e.payload == nil)
			assert(e.event == "turn.completed" and e.backend == "pi" and e.logicalId == "L")
			seen = seen + 1
		end)
		m.command("check", function(ctx) ctx:notify(tostring(seen)) end)
	end}`)
	m, tg := tgManager(t, dir)
	if err := m.Reload([]string{TGNotifyID, "observer"}); err != nil {
		t.Fatal(err)
	}
	emit := func(gen uint64, input string) {
		m.EmitNotice(gen, notify.Event{
			Event: "turn.completed", Backend: "pi", Session: notify.Session{LogicalID: "L"},
			Turn: &notify.Turn{Input: input, Output: "answer"},
		})
	}
	gen := m.NotificationGeneration()
	emit(0, "stale") // turn started before the plugin was enabled
	for _, input := range []string{"skip", "method", "url", "chat", "send"} {
		emit(gen, input)
	}
	// These commands run after the callbacks on each VM's job queue.
	run(t, m, "observer.check", "", Result{Notify: "6"})
	run(t, m, "tgNotify.check", "", Result{Notify: "5:1"})
	// A saved function must not give commands permission to send.
	run(t, m, "tgNotify.late", "", Result{Notify: "false"})
	r := tg.next(t)
	if r.url != tgURL || len(r.body) != 2 || r.body["chat_id"] != "-100123" || r.body["text"] != "send:answer" {
		t.Fatalf("expected the Lua-defined message, got %s %s", r.url, r.raw)
	}
	tg.quiet(t)
}
