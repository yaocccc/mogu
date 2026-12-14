package plugin

import (
	"encoding/json"
	"encoding/xml"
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

// TGNotifyID is the shipped example's ID. Production code no longer knows it:
// Telegram configuration, URL and body all live in examples/plugins/tgNotify.lua.
const TGNotifyID = "tgNotify"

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
	installTGNotifyAs(t, dir, TGNotifyID)
}

// installTGNotifyAs installs the shipped script under another plugin ID.
func installTGNotifyAs(t *testing.T, dir, id string) {
	t.Helper()
	code, err := os.ReadFile("../../../examples/plugins/tgNotify.lua")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.Replace(string(code), `id = "tgNotify"`, `id = "`+id+`"`, 1)
	if id != TGNotifyID && src == string(code) {
		t.Fatal("example ID not found")
	}
	write(t, dir, id+".lua", src)
}

// emitNow sends an event pinned to the current generation.
func emitNow(m *Manager, event string) {
	m.EmitNotice(m.NotificationGeneration(), notify.Event{Event: event})
}

// The shipped plugin formats every event and selects Telegram's HTML mode.
func TestTGNotifyExample(t *testing.T) {
	dir := t.TempDir()
	installTGNotify(t, dir)
	m, tg := tgManager(t, dir)
	if err := m.Reload([]string{TGNotifyID}); err != nil {
		t.Fatal(err)
	}
	// Without plugins/config.json the plugin loads but subscribes to nothing.
	if m.NotificationSubscribed(m.NotificationGeneration(), "") {
		t.Fatal("unconfigured plugin subscribed to event bodies")
	}
	emitNow(m, "turn.failed")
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
		if !m.NotificationSubscribed(gen, e.Event) {
			t.Fatalf("%s not subscribed", e.Event)
		}
		m.EmitNotice(gen, e)
	}
	want := map[string]string{
		"✅ <b>已完成</b> · <code>mogu</code> · 1 分 5 秒": "\n\n<blockquote expandable>修复 bug</blockquote>\n\n" + strings.Repeat("长", 999) + "…",
		"❌ <b>失败</b> · <code>mogu</code>":            "\n\n<blockquote expandable>修复 bug</blockquote>\n\n<b>失败原因</b>\nboom",
		"⏹ <b>已中止</b> · <code>mogu</code>":           "\n\n<blockquote expandable>修复 bug</blockquote>",
		"❓ <b>等待你回答</b> · <code>mogu</code>":         "\n<b>修复 bug</b>\n\n<b>1. 选哪个？</b>\n• A\n• B",
		"🔐 <b>等待审批</b> · <code>mogu</code>":          "\n<b>修复 bug</b>\n\n<b>运行命令</b>\n<pre>make test</pre>",
	}
	for range events {
		r := tg.next(t)
		text, _ := r.body["text"].(string)
		preview, _ := r.body["link_preview_options"].(map[string]any)
		if r.url != tgURL || !strings.HasPrefix(r.contentType, "application/json") || r.body["chat_id"] != "-100123" ||
			len(r.body) != 4 || r.body["parse_mode"] != "HTML" || preview["is_disabled"] != true || strings.Contains(r.raw, tgToken) {
			t.Fatalf("request %s %s", r.url, r.raw)
		}
		if !utf8.ValidString(text) || len(text) > 4000 {
			t.Fatalf("text not clipped safely: %d bytes", len(text))
		}
		head, _, _ := strings.Cut(text, "\n")
		if body, ok := want[head]; !ok || text != head+body {
			t.Fatalf("unexpected message %q", text)
		}
		delete(want, head)
	}
	tg.quiet(t)
}

func TestTGNotifyHTML(t *testing.T) {
	dir := t.TempDir()
	installTGNotify(t, dir)
	write(t, dir, "config.json", tgConfig(tgTarget))
	m, tg := tgManager(t, dir)
	if err := m.Reload([]string{TGNotifyID}); err != nil {
		t.Fatal(err)
	}
	render := func(e notify.Event) string {
		t.Helper()
		m.EmitNotice(m.NotificationGeneration(), e)
		return tg.next(t).body["text"].(string)
	}

	const input = "修复 Pi 额度采集失败导致目录丢失及停采，修复该问题，失败时则仅返回成功的项目即可，不该导致采集停止。"
	const summary = "已修复 Pi 额度采集失败导致目录丢失及停采的问题。"
	const result = "已验证关闭 Codex 周额度、仅开启余额时，连续采集失败后仍能自动恢复，且不影响 Claude 额度。\n\n相关单元测试及 Race 测试均通过。"
	got := render(notify.Event{
		Event:   "turn.completed",
		Session: notify.Session{Project: "mogu", Title: "[1]套餐用量插件化"},
		Turn: &notify.Turn{
			Input: input,
			Output: summary + "\n\n- 部分采集失败时，仅返回成功项或有效缓存，不生成失败占位项。\n" +
				"- 保留原有额度目录和开关状态，不因采集失败停止轮询。\n" +
				"* 服务恢复后自动重新显示额度，无需手动操作。\n\n" + result,
			DurationMs: 242000,
		},
	})
	want := "✅ <b>已完成</b> · <code>mogu</code> · 4 分 2 秒\n<b>[1]套餐用量插件化</b>\n\n" +
		"<blockquote expandable>" + input + "</blockquote>\n\n" + summary + "\n\n" +
		"• 部分采集失败时，仅返回成功项或有效缓存，不生成失败占位项。\n" +
		"• 保留原有额度目录和开关状态，不因采集失败停止轮询。\n" +
		"• 服务恢复后自动重新显示额度，无需手动操作。\n\n" + result
	if got != want {
		t.Fatalf("layout: %q", got)
	}

	got = render(notify.Event{
		Event:   "turn.completed",
		Session: notify.Session{Project: "<p>", Title: "A & B"},
		Turn:    &notify.Turn{Input: "</blockquote>&", Output: "<b>unsafe</b> " + strings.Repeat("&", 5000)},
	})
	want = "✅ <b>已完成</b> · <code>&lt;p&gt;</code>\n<b>A &amp; B</b>\n\n" +
		"<blockquote expandable>&lt;/blockquote&gt;&amp;</blockquote>\n\n" +
		"&lt;b&gt;unsafe&lt;/b&gt; " + strings.Repeat("&amp;", 2997-len("<b>unsafe</b> ")) + "…"
	if got != want {
		t.Fatalf("unescaped or damaged markup (%d bytes)", len(got))
	}
	got = render(notify.Event{Event: "approval.required", Approval: &notify.Approval{Description: "a && b </pre>"}})
	if got != "🔐 <b>等待审批</b>\n<pre>a &amp;&amp; b &lt;/pre&gt;</pre>" {
		t.Fatalf("unsafe command or invented project: %q", got)
	}

	// The raw HTML can exceed 4096 bytes. Count decoded text and check
	// that repeated clipping never leaves an open tag or partial entity.
	questions := make([]notify.Question, 6)
	for i := range questions {
		q := notify.Question{Question: strings.Repeat("<", 500)}
		for range 9 {
			q.Options = append(q.Options, strings.Repeat("&", 100))
		}
		questions[i] = q
	}
	got = render(notify.Event{Event: "input.required", Questions: questions})
	decoder := xml.NewDecoder(strings.NewReader("<root>" + got + "</root>"))
	n := 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if data, ok := token.(xml.CharData); ok {
			n += utf8.RuneCount(data)
		}
	}
	if n < 3000 || n > 4096 || !strings.HasSuffix(got, "…") {
		t.Fatalf("question budget: %d characters", n)
	}
}

// The script validates its own group; a bad group fails only its setup,
// never leaks the token and never starts delivery.
func TestTGNotifyConfig(t *testing.T) {
	dir := t.TempDir()
	installTGNotify(t, dir)
	write(t, dir, "other.lua", `return {id="other", setup=function(m) m.command("ping", function(c) c:notify("pong") end) end}`)
	m, tg := tgManager(t, dir)
	ids := []string{"other", TGNotifyID}
	reload := func(raw string, valid bool) {
		t.Helper()
		write(t, dir, "config.json", raw)
		err := m.Reload(ids)
		if valid != (err == nil) || err != nil && strings.Contains(err.Error(), "SECRET") {
			t.Fatalf("%s: %v", raw, err)
		}
	}
	// Rejected by the script itself: the other plugin keeps working.
	for _, raw := range []string{
		`{"tg_token":"123:SECRET"}`, `{"tg_chat":"1"}`, `{"tg_token":"","tg_chat":"1"}`,
		`{"tg_token":"123:SECRET","tg_chat":""}`, `{"tg_token":"123:SECRET","tg_chat":"1","url":"https://x"}`,
		`{"tg_token":"SECRET/../x","tg_chat":"1"}`, `{"tg_token":"123:SECRET?x=1","tg_chat":"1"}`,
		`{"tg_token":":SECRET","tg_chat":"1"}`, `{"tg_token":"123:","tg_chat":"1"}`, `{"tg_token":123,"tg_chat":"1"}`,
		`{"tg_token":"123:SECRET","tg_chat":1.5}`, `{"tg_token":"123:SECRET","tg_chat":true}`,
		`{"tg_token":"123:SECRET","tg_chat":0}`, `{"tg_token":"123:SECRET","tg_chat":9007199254740992}`,
		`{"tg_token":"123:SECRET","tg_chat":"01"}`, `{"tg_token":"123:SECRET","tg_chat":"-"}`,
		`{"tg_token":"123:SECRET","tg_chat":"1/../x"}`, `{"tg_token":"123:SECRET","tg_chat":"@"}`,
		`{"tg_token":"123:SECRET","tg_chat":"@a-b"}`, `{"tg_token":"123:SECRET","tg_chat":["1"]}`,
	} {
		reload(tgConfig(raw), false)
		if m.NotificationSubscribed(m.NotificationGeneration(), "") {
			t.Fatalf("%s left delivery enabled", raw)
		}
		if r, err := m.Run(t.Context(), "other.ping", ""); err != nil || r.Notify != "pong" {
			t.Fatalf("%s blocked another plugin: %v", raw, err)
		}
	}
	// A malformed file is still rejected as a whole by the host.
	for _, raw := range []string{`null`, `[]`, `{"tg_token":"123:SECRET","tg_chat":null}`,
		`{"tg_token":"123:SECRET","tg_token":"1:a","tg_chat":"1"}`, `{"tg_token":"123:SECRET","tg_chat":"1"} {}`} {
		reload(tgConfig(raw), false)
		if m.NotificationSubscribed(m.NotificationGeneration(), "") {
			t.Fatalf("%s left delivery enabled", raw)
		}
	}
	// Both fields empty, or no group of its own, means "not configured".
	for _, raw := range []string{`{}`, `{"tg_token":"","tg_chat":""}`} {
		reload(tgConfig(raw), true)
		if m.NotificationSubscribed(m.NotificationGeneration(), "") {
			t.Fatal("empty configuration enabled delivery")
		}
	}
	reload(`{"other":{"tg_token":"123:fake","tg_chat":"1"}}`, true)
	emitNow(m, "turn.failed")
	if m.NotificationSubscribed(m.NotificationGeneration(), "") {
		t.Fatal("another plugin's group enabled delivery")
	}
	tg.quiet(t)
	// Integer chat IDs keep full precision and are sent as strings.
	for raw, chat := range map[string]string{
		`{"tg_token":"123:fake","tg_chat":-1001234567890123}`:      "-1001234567890123",
		`{"tg_token":"123:fake","tg_chat":9007199254740991}`:       "9007199254740991",
		`{"tg_token":"123:fake","tg_chat":"-1001234567890123456"}`: "-1001234567890123456",
		`{"tg_token":"123:fake","tg_chat":"@my_channel"}`:          "@my_channel",
	} {
		reload(tgConfig(raw), true)
		emitNow(m, "turn.failed")
		if r := tg.next(t); r.body["chat_id"] != chat || r.url != tgURL {
			t.Fatalf("chat %s: %s", chat, r.raw)
		}
	}
	reload(tgConfig(`{"tg_token":"456:a-b_C","tg_chat":"1"}`), true)
	emitNow(m, "turn.failed")
	if r := tg.next(t); r.url != "https://api.telegram.org/bot456:a-b_C/sendMessage" {
		t.Fatalf("url %s", r.url)
	}

	path := write(t, dir, "config.json", tgConfig(tgTarget)+strings.Repeat(" ", maxSource))
	if m.Reload(ids) == nil {
		t.Fatal("accepted oversized configuration")
	}
	write(t, dir, "config.json", tgConfig(tgTarget))
	if err := os.Chmod(path, 0640); err != nil {
		t.Fatal(err)
	}
	if m.Reload(ids) == nil {
		t.Fatal("accepted a group-readable configuration")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(write(t, dir, "other.json", tgConfig(tgTarget)), path); err != nil {
		t.Fatal(err)
	}
	if m.Reload(ids) == nil || m.NotificationSubscribed(m.NotificationGeneration(), "") {
		t.Fatal("accepted a symlinked configuration")
	}
	emitNow(m, "turn.failed")
	tg.quiet(t)
}

func TestTGNotifyTransactions(t *testing.T) {
	dir := t.TempDir()
	installTGNotify(t, dir)
	write(t, dir, "config.json", tgConfig(tgTarget))
	m, tg := tgManager(t, dir)
	fail := func() error { return errors.New("not saved") }
	if err := m.SetEnabled(TGNotifyID, true, fail); err == nil || m.NotificationSubscribed(m.NotificationGeneration(), "") {
		t.Fatal("failed enable started delivery")
	}
	emitNow(m, "turn.failed")
	tg.quiet(t)
	delivers := func(gen uint64, want bool) {
		t.Helper()
		m.EmitNotice(gen, notify.Event{Event: "turn.failed"})
		if want {
			tg.next(t)
		} else {
			tg.quiet(t)
		}
	}
	enable := func() uint64 {
		t.Helper()
		if err := m.SetEnabled(TGNotifyID, true, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		gen := m.NotificationGeneration()
		if !m.NotificationSubscribed(gen, "turn.failed") {
			t.Fatal("not subscribed")
		}
		return gen
	}
	first := enable()
	delivers(first, true)
	if err := m.SetEnabled(TGNotifyID, false, fail); err == nil || !m.NotificationSubscribed(first, "turn.failed") {
		t.Fatal("failed disable interrupted delivery")
	}
	delivers(first, true)

	// A changed group that fails the script's own check revokes delivery.
	write(t, dir, "config.json", tgConfig(`{"tg_token":"123:SECRET","tg_chat":"1","x":1}`))
	err := m.Reload([]string{TGNotifyID})
	if err == nil || strings.Contains(err.Error(), "SECRET") || m.NotificationSubscribed(first, "") {
		t.Fatal("invalid configuration was not safely rejected")
	}
	delivers(first, false)
	write(t, dir, "config.json", tgConfig(tgTarget))
	second := enable()
	delivers(first, false) // a restored target never inherits old turns
	delivers(second, true)

	// A broken script with an unchanged group keeps the old VM and delivery.
	write(t, dir, "tgNotify.lua", `error("broken")`)
	if err := m.Reload([]string{TGNotifyID}); err == nil || !m.NotificationSubscribed(second, "turn.failed") {
		t.Fatal("unchanged configuration lost delivery on a failed reload")
	}
	delivers(second, true)
	// A broken script with a changed group cannot validate the new target:
	// the retained VM stops delivering rather than reuse the old token.
	write(t, dir, "config.json", tgConfig(`{"tg_token":"456:other","tg_chat":"-100123"}`))
	if err := m.Reload([]string{TGNotifyID}); err == nil || m.NotificationSubscribed(second, "") ||
		m.NotificationSubscribed(m.NotificationGeneration(), "") {
		t.Fatal("retained VM kept delivering after its group changed")
	}
	delivers(second, false)
	delivers(m.NotificationGeneration(), false)

	installTGNotify(t, dir)
	third := enable()
	delivers(third, true)
	if err := m.SetEnabled(TGNotifyID, false, func() error { return nil }); err != nil ||
		m.NotificationSubscribed(m.NotificationGeneration(), "") {
		t.Fatal("disabled plugin still delivers")
	}
	delivers(third, false)
	m.Close()
	if m.NotificationSubscribed(m.NotificationGeneration(), "") {
		t.Fatal("delivery survived Close")
	}
}

// Nothing in the host depends on the ID: a renamed copy reads its own
// group and delivers, while the "tgNotify" group is just another group.
func TestTGNotifyRenamed(t *testing.T) {
	dir := t.TempDir()
	installTGNotifyAs(t, dir, "alerts")
	write(t, dir, "config.json", `{"tgNotify":{"tg_token":"999:x","tg_chat":"5"},"alerts":`+tgTarget+`}`)
	m, tg := tgManager(t, dir)
	if err := m.Reload([]string{"alerts"}); err != nil {
		t.Fatal(err)
	}
	m.EmitNotice(m.NotificationGeneration(), notify.Event{Event: "approval.required",
		Session: notify.Session{Project: "mogu"}, Approval: &notify.Approval{Title: "运行命令"}})
	r := tg.next(t)
	if text, _ := r.body["text"].(string); r.url != tgURL || r.body["chat_id"] != "-100123" || !strings.HasPrefix(text, "🔐 <b>等待审批</b> · <code>mogu</code>") {
		t.Fatalf("request %s %s", r.url, r.raw)
	}
	tg.quiet(t)
}
