package plugin

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/plugin/notify"
)

const (
	tgToken  = "123:fake"
	tgTarget = `{"tg_token":"123:fake","tg_chat":"-100123"}`
	tgURL    = "https://api.telegram.org/bot123:fake/sendMessage"
)

// tgConfig places a raw tgNotify section in the shared plugins/config.json,
// next to another plugin's group.
func tgConfig(section string) string {
	return `{"other":{},"tgNotify":` + section + `}`
}

type tgRequest struct {
	url, contentType string
	body             map[string]any
	raw              string
}

// fakeTelegram intercepts every request; tests never reach the network.
type fakeTelegram chan tgRequest

func (f fakeTelegram) RoundTrip(r *http.Request) (*http.Response, error) {
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	var body map[string]any
	_ = json.Unmarshal(b, &body)
	if r.Method == http.MethodPost {
		f <- tgRequest{url: r.URL.String(), contentType: r.Header.Get("Content-Type"), body: body, raw: string(b)}
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r,
		Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
}

func (f fakeTelegram) next(t *testing.T) tgRequest {
	t.Helper()
	select {
	case r := <-f:
		return r
	case <-time.After(3 * time.Second):
		t.Fatal("missing Telegram request")
		return tgRequest{}
	}
}

func (f fakeTelegram) quiet(t *testing.T) {
	t.Helper()
	select {
	case r := <-f:
		t.Fatalf("unexpected Telegram request: %s", r.raw)
	case <-time.After(100 * time.Millisecond):
	}
}

func tgManager(t *testing.T, dir string) (*Manager, fakeTelegram) {
	t.Helper()
	tg := make(fakeTelegram, 16)
	m := New(dir, nil)
	m.SetNotificationHost(t.Context(), "fixture", tg)
	t.Cleanup(m.Close)
	return m, tg
}

func installTGNotify(t *testing.T, dir string) {
	t.Helper()
	code, err := os.ReadFile("../../../examples/plugins/tgNotify.lua")
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "tgNotify.lua", string(code))
}

// The shipped plugin formats every event itself and posts plain text.
func TestTGNotifyExample(t *testing.T) {
	dir := t.TempDir()
	installTGNotify(t, dir)
	m, tg := tgManager(t, dir)
	if err := m.Reload([]string{TGNotifyID}); err != nil {
		t.Fatal(err)
	}
	// Without plugins/config.json the plugin loads but never sends.
	m.EmitNotice(m.NotificationGeneration(), notify.Event{Event: "turn.failed"})
	tg.quiet(t)

	write(t, dir, "config.json", tgConfig(tgTarget))
	if err := m.Reload([]string{TGNotifyID}); err != nil {
		t.Fatal(err)
	}
	gen := m.NotificationGeneration()
	session := notify.Session{LogicalID: "L", Title: "修复 bug", Project: "mogu", CWD: "/w/mogu"}
	long := strings.Repeat("长", 2000) // 6000 bytes
	events := []notify.Event{
		{Event: "turn.completed", Session: session, Turn: &notify.Turn{Input: "修复 bug", Output: long, DurationMs: 65000}},
		{Event: "turn.failed", Session: session, Turn: &notify.Turn{Input: "修复 bug"}, Error: &notify.Error{Type: "turn_failed", Message: "boom"}},
		{Event: "turn.cancelled", Session: session, Turn: &notify.Turn{Input: "修复 bug"}},
		{Event: "input.required", Session: session, Questions: []notify.Question{{Question: "选哪个？", Options: []string{"A", "B"}}}},
		{Event: "approval.required", Session: session, Approval: &notify.Approval{Type: "command", Title: "运行命令", Description: "make test"}},
	}
	for _, e := range events {
		m.EmitNotice(gen, e)
	}
	want := map[string][]string{
		"✅ 已完成 · mogu（1 分 5 秒）": {"输入：修复 bug", "回复：\n长长"},
		"❌ 失败 · mogu":           {"原因：boom"},
		"⏹ 已中止 · mogu":          {"输入：修复 bug"},
		"❓ 等待你回答 · mogu":        {"1. 选哪个？", "选项：A / B"},
		"🔐 等待审批 · mogu":         {"操作：运行命令", "make test"},
	}
	for range events {
		r := tg.next(t)
		text, _ := r.body["text"].(string)
		preview, _ := r.body["link_preview_options"].(map[string]any)
		if r.url != tgURL || !strings.HasPrefix(r.contentType, "application/json") || r.body["chat_id"] != "-100123" ||
			preview["is_disabled"] != true || r.body["parse_mode"] != nil || strings.Contains(r.raw, tgToken) {
			t.Fatalf("request %s %s", r.url, r.raw)
		}
		if !utf8.ValidString(text) || len(text) > 4000 {
			t.Fatalf("text not clipped safely: %d bytes", len(text))
		}
		head, _, _ := strings.Cut(text, "\n")
		parts, ok := want[head]
		if !ok {
			t.Fatalf("unexpected message %q", text)
		}
		delete(want, head)
		for _, p := range parts {
			if !strings.Contains(text, p) {
				t.Fatalf("%q lacks %q", text, p)
			}
		}
		// The title equals the input, so it appears only once.
		if strings.Count(text, "修复 bug") > 1 {
			t.Fatalf("repeated title %q", text)
		}
		if strings.HasPrefix(head, "✅") && !strings.HasSuffix(text, "…") {
			t.Fatalf("long reply not marked as clipped: %q", text[len(text)-12:])
		}
	}
	tg.quiet(t)
}

func TestTGNotifyConfig(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "tgNotify.lua", `return {id="tgNotify", setup=function(m)
		m.on("turn.failed", function(e)
			if e.payload then
				assert(type(m.config.tg_chat) == "string" and m.config.tg_token == nil)
				m.http.post("sendMessage", {json={chat_id=m.config.tg_chat, text="t"}})
			end
		end)
	end}`)
	m, tg := tgManager(t, dir)
	reload := func(raw string, valid bool) {
		t.Helper()
		write(t, dir, "config.json", raw)
		err := m.Reload([]string{TGNotifyID})
		if valid != (err == nil) || err != nil && strings.Contains(err.Error(), "SECRET") {
			t.Fatalf("%s: %v", raw, err)
		}
	}
	for _, raw := range []string{
		`null`, `[]`, `{"tg_token":"123:SECRET","tg_chat":null}`, `{"tg_token":"123:SECRET"}`,
		`{"tg_token":"123:SECRET","tg_chat":"1","url":"https://x"}`, `{"tg_token":"123:SECRET","tg_token":"1:a","tg_chat":"1"}`,
		`{"tg_token":"SECRET/../x","tg_chat":"1"}`, `{"tg_token":"123:SECRET","tg_chat":1.5}`, `{"tg_token":"123:SECRET","tg_chat":true}`,
		`{"tg_token":"123:SECRET","tg_chat":""}`, `{"tg_token":"123:SECRET","tg_chat":"1"} {}`,
	} {
		reload(tgConfig(raw), false)
		if m.NotificationSubscribed(m.NotificationGeneration(), "") {
			t.Fatalf("%s left delivery enabled", raw)
		}
	}
	// Both fields empty, or no tgNotify section at all, means "not configured".
	reload(tgConfig(`{"tg_token":"","tg_chat":""}`), true)
	if m.NotificationSubscribed(m.NotificationGeneration(), "") {
		t.Fatal("empty configuration enabled delivery")
	}
	reload(`{"other":{"tg_token":"123:fake","tg_chat":"1"}}`, true)
	m.EmitNotice(m.NotificationGeneration(), notify.Event{Event: "turn.failed"})
	if m.NotificationSubscribed(m.NotificationGeneration(), "") {
		t.Fatal("missing tgNotify section enabled delivery")
	}
	tg.quiet(t)
	// Integer chat IDs keep full precision and reach Lua as strings.
	for raw, chat := range map[string]string{
		`{"tg_token":"123:fake","tg_chat":-1001234567890123}`: "-1001234567890123",
		`{"tg_token":"123:fake","tg_chat":"@channel"}`:        "@channel",
	} {
		reload(tgConfig(raw), true)
		m.EmitNotice(m.NotificationGeneration(), notify.Event{Event: "turn.failed"})
		if r := tg.next(t); r.body["chat_id"] != chat || r.url != tgURL {
			t.Fatalf("chat %s: %s", chat, r.raw)
		}
	}

	path := write(t, dir, "config.json", tgConfig(tgTarget)+strings.Repeat(" ", maxSource))
	if m.Reload([]string{TGNotifyID}) == nil {
		t.Fatal("accepted oversized configuration")
	}
	write(t, dir, "config.json", tgConfig(tgTarget))
	if err := os.Chmod(path, 0640); err != nil {
		t.Fatal(err)
	}
	if m.Reload([]string{TGNotifyID}) == nil {
		t.Fatal("accepted a group-readable configuration")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(write(t, dir, "other.json", tgConfig(tgTarget)), path); err != nil {
		t.Fatal(err)
	}
	if m.Reload([]string{TGNotifyID}) == nil || m.NotificationSubscribed(m.NotificationGeneration(), "") {
		t.Fatal("accepted a symlinked configuration")
	}
	tg.quiet(t)
}

func TestTGNotifyTransactions(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "tgNotify.lua", `return {id="tgNotify", setup=function(m) m.on("turn.failed", function() end) end}`)
	write(t, dir, "config.json", tgConfig(tgTarget))
	m, _ := tgManager(t, dir)
	fail := func() error { return errors.New("not saved") }
	if err := m.SetEnabled(TGNotifyID, true, fail); err == nil || m.NotificationGeneration() != 0 {
		t.Fatal("failed enable started delivery")
	}
	enable := func() uint64 {
		t.Helper()
		if err := m.SetEnabled(TGNotifyID, true, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		gen := m.NotificationGeneration()
		if !m.NotificationSubscribed(gen, "turn.failed") || m.NotificationSubscribed(gen, "turn.completed") {
			t.Fatal("wrong subscriptions")
		}
		return gen
	}
	first := enable()
	if err := m.SetEnabled(TGNotifyID, false, fail); err == nil || m.NotificationGeneration() != first {
		t.Fatal("failed disable interrupted delivery")
	}
	write(t, dir, "config.json", tgConfig(`{"tg_token":"123:SECRET","tg_chat":"1","x":null}`))
	err := m.Reload([]string{TGNotifyID})
	if err == nil || strings.Contains(err.Error(), "SECRET") || m.NotificationSubscribed(first, "") {
		t.Fatal("invalid configuration was not safely rejected")
	}
	write(t, dir, "config.json", tgConfig(tgTarget))
	second := enable()
	if first == second || m.NotificationSubscribed(first, "turn.failed") {
		t.Fatal("restored target inherited old turns")
	}
	// A failed source reload keeps the VM but still follows a new token.
	write(t, dir, "tgNotify.lua", `error("broken")`)
	write(t, dir, "config.json", tgConfig(`{"tg_token":"456:other","tg_chat":"-100123"}`))
	if err := m.Reload([]string{TGNotifyID}); err == nil || m.NotificationSubscribed(second, "") ||
		!m.NotificationSubscribed(m.NotificationGeneration(), "turn.failed") {
		t.Fatal("retained VM did not respect target rotation")
	}
	if err := m.SetEnabled(TGNotifyID, false, func() error { return nil }); err != nil ||
		m.NotificationSubscribed(m.NotificationGeneration(), "") {
		t.Fatal("disabled plugin still delivers")
	}
	m.Close()
	if m.NotificationSubscribed(m.NotificationGeneration(), "") {
		t.Fatal("delivery survived Close")
	}
}
