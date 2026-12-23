//go:build linux

package daemon_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/plugin/notify"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// notifierID is deliberately not the shipped example's ID: delivery depends
// only on the script's own subscriptions and config group.
const notifierID = "notifier"

// The test script forwards the original payload so these tests exercise event
// production independently of the example plugin's Telegram text formatting.
// Like the example, it builds the URL from its own group and subscribes to
// event bodies only when configured.
const notifierFixture = `return {id="notifier", description="Test", onLoad=function(m)
	local c = m.config
	if not c.tg_token then return end
	local url = "https://api.telegram.org/bot" .. c.tg_token .. "/sendMessage"
	local function send(e)
		if e.payload then
			assert(m.http.post(url, {json={chat_id=c.tg_chat, text="test", payload=e.payload}}))
		end
	end
	for _, name in ipairs({"turn.completed", "turn.failed", "turn.cancelled", "input.required", "approval.required"}) do
		m.on(name, send, {payload=true})
	end
end}`

type telegramMessage struct {
	ChatID  string       `json:"chat_id"`
	Text    string       `json:"text"`
	Payload notify.Event `json:"payload"`
}

type notifications chan telegramMessage

func (events notifications) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	if r.Method != http.MethodPost || r.URL.String() != "https://api.telegram.org/bot123:fake/sendMessage" {
		return nil, errors.New("unexpected Telegram request")
	}
	var msg telegramMessage
	if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
		return nil, err
	}
	select {
	case events <- msg:
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

func (events notifications) install(t *testing.T, cfg *daemon.Config) {
	t.Helper()
	daemon.SetNotificationTransport(cfg, events)
	dir := filepath.Join(cfg.StateDir, "plugins")
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, notifierID+".lua"), []byte(notifierFixture), 0600))
}

// writeTelegramChat stores the notifier's section of the shared private
// plugins/config.json; "" leaves only another plugin's group, so nothing is sent.
func writeTelegramChat(t *testing.T, state, chat string) {
	t.Helper()
	path := filepath.Join(state, "plugins", "config.json")
	config := map[string]any{"other": map[string]string{}}
	if chat != "" {
		config[notifierID] = map[string]string{"tg_token": "123:fake", "tg_chat": chat}
	}
	writeJSON(t, path, config)
}

func notifyFixture(t *testing.T) (edgeFixture, notifications) {
	t.Helper()
	return telegramFixture(t, true)
}

func telegramFixture(t *testing.T, enabled bool) (edgeFixture, notifications) {
	t.Helper()
	events := make(notifications, 16)
	return edgeBackendFixture(t, func(cfg *daemon.Config) {
		events.install(t, cfg)
		writeTelegramChat(t, cfg.StateDir, "123")
		cfg.Plugins = []string{}
		if enabled {
			cfg.Plugins = []string{notifierID}
		}
		// mogud loads the list from mogud.json, which plugins.setEnabled rereads.
		writeJSON(t, filepath.Join(cfg.StateDir, proto.DaemonConfigFile), map[string]any{"plugins": cfg.Plugins})
	}), events
}

func (events notifications) next(t *testing.T, kind string) notify.Event {
	t.Helper()
	return events.nextChat(t, "123", kind)
}

func (events notifications) nextChat(t *testing.T, chat, kind string) notify.Event {
	t.Helper()
	select {
	case msg := <-events:
		require.That(t, msg.ChatID == chat && msg.Text == "test", msg)
		event := msg.Payload
		require.That(t, event.Event == kind && event.ID != "" && event.Session.CWD != "", event)
		return event
	case <-time.After(4 * time.Second):
		t.Fatal("missing notification: ", kind)
		return notify.Event{}
	}
}

func (events notifications) quiet(t *testing.T) {
	t.Helper()
	select {
	case event := <-events:
		t.Fatalf("unexpected notification: %+v", event)
	case <-time.After(100 * time.Millisecond):
	}
}

func heldNoticePi(t *testing.T) (edgeFixture, proto.SessionMeta, notifications) {
	t.Helper()
	e, events := notifyFixture(t)
	m := openEdgePi(e)
	e.submit(m.Session, e.pi, "active", "/fixture-hold", m.SelectionVersion, "accepted")
	return e, m, events
}

func TestNotifyBackgroundPi(t *testing.T) {
	e, _, events := heldNoticePi(t)
	e.w.c.CloseNow()
	info := e.piControlRef(t)
	e.control(t, info,
		`{"type":"message_end","message":{"role":"assistant","stopReason":"error","content":[]}}`,
		`{"type":"auto_retry_start"}`, `{"type":"agent_start"}`,
		`{"type":"message_end","message":{"role":"assistant","stopReason":"toolUse","content":[{"type":"text","text":"not final"}]}}`,
		`{"type":"agent_end"}`)
	events.quiet(t)
	e.control(t, info,
		`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"thinking","thinking":"private"},{"type":"text","text":"done"}]}}`,
		`{"type":"agent_end"}`, `{"type":"agent_settled"}`)
	first := events.next(t, "turn.completed")
	require.That(t, first.Backend == "pi" && first.Turn != nil && first.Session.CWD == e.root && first.Turn.Input == "/fixture-hold" && first.Turn.Output == "done", first)
	e.w = recoveryPeer(t, e.fixture)
	// Turn completion can precede publication of the new Pi file's identity.
	e.await(t, "pi-create", "bound")
	coldEdge(t, e, first.Session.LogicalID)
	events.quiet(t)
}

func TestNotifyPiQueue(t *testing.T) {
	e, events := notifyFixture(t)
	m := openEdgePi(e)
	e.submit(m.Session, e.pi, "one", "/fixture-hold", m.SelectionVersion, "accepted")
	e.submit(m.Session, e.pi, "two", "second", m.SelectionVersion, "queued")
	e.control(t, e.piControlRef(t),
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"first answer"}]}}`,
		`{"type":"agent_settled"}`)
	results := map[string]string{}
	for range 2 {
		event := events.next(t, "turn.completed")
		results[event.Turn.Input] = event.Turn.Output
	}
	require.That(t, results["/fixture-hold"] == "first answer" && results["second"] == "Fixture prompt completed", results)
	events.quiet(t)
}

// A configured chat alone is not enough: delivery follows the plugin switch.
func TestNotifyFollowsPluginSwitch(t *testing.T) {
	e, events := telegramFixture(t, false)
	m := openEdgePi(e)
	turn := func(id string) {
		t.Helper()
		e.submitCompleted(t, m.Session, e.pi, id, id, m.SelectionVersion)
	}
	set := func(on bool) {
		t.Helper()
		callResult[proto.PluginList](e.w, proto.MethodPluginsSetEnabled, proto.PluginSetEnabledParams{ID: notifierID, Enabled: on})
	}
	turn("off")
	events.quiet(t)
	set(true)
	turn("on")
	ev := events.next(t, "turn.completed")
	require.That(t, ev.Turn != nil && ev.Turn.Input == "on", ev)
	set(false)
	turn("disabled")
	events.quiet(t)
}

func TestNotifyPiTerminalEvidence(t *testing.T) {
	for _, kind := range []string{"failed", "failed-then-late", "cancelled", "unknown"} {
		t.Run(kind, func(t *testing.T) {
			e, m, events := heldNoticePi(t)
			info := e.piControlRef(t)
			switch kind {
			case "cancelled":
				e.w.call("session.abort", proto.SessionRef{Session: m.Session}, nil)
			case "failed", "failed-then-late":
				e.control(t, info, `{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"private diagnostic","content":[]}}`)
				if kind == "failed-then-late" {
					// No retry or new run: later messages cannot clear this failure.
					e.control(t, info, `{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":"late"}}`)
					kind = "failed"
				}
				e.control(t, info, `{"type":"agent_settled"}`)
			case "unknown":
				// An idle proof with no terminal assistant message is not a success.
				e.control(t, info, `{"type":"agent_settled"}`)
				e.await(t, "active", "completed")
				events.quiet(t)
				return
			}
			event := events.next(t, "turn."+kind)
			require.That(t, event.Turn != nil && event.Turn.Output == "" && (event.Error == nil || !strings.Contains(event.Error.Message, "private diagnostic")), event)
			events.quiet(t)
		})
	}
}

func TestNotifyPiDialog(t *testing.T) {
	e, m, events := heldNoticePi(t)
	info := e.piControlRef(t)
	const ask = `{"type":"extension_ui_request","method":"select","id":"ask","title":"Which?","options":["a","b"],"message":"private details"}`
	// A machine form must not send its private payload to notification plugins.
	e.control(t, info,
		`{"type":"extension_ui_request","method":"input","id":"settings","title":"sample:settings:v1","placeholder":"private payload"}`,
		ask, ask)
	event := events.next(t, "input.required")
	require.That(t, len(event.Questions) == 1, event)
	q := event.Questions[0]
	require.That(t, q.Question == "Which?" && !q.MultiSelect && len(q.Options) == 2 && q.Options[0] == "a" && q.Options[1] == "b", q)
	require.That(t, !strings.Contains(stringify(event), "private details"))
	recoveryPeer(t, e.fixture).snapshot(m.Session)
	events.quiet(t)
}

func TestNotifyCodexMultipleQuestionsRejected(t *testing.T) {
	e, events := notifyFixture(t)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"input"}, "multipleQuestions": true})
	o := callResult[proto.SessionOpened](e.w, "session.new", proto.SessionNewParams{Cwd: e.root, CreationID: "fresh", RouteID: e.cx})
	m := e.w.snapshot(o.Session.Session).Meta
	e.submit(m.Session, e.cx, "test", "hello", m.SelectionVersion, "accepted")
	events.next(t, "turn.cancelled")
	require.That(t, e.cxCount(t, "input-rpc-error") == 1 && e.cxCount(t, "input-accepted") == 0 && e.cxCount(t, "turn/start") == 1, "expected a rejection, not an answer or a new turn")
	events.quiet(t)
}

func TestNotifyPiHandledThenRedacted(t *testing.T) {
	e, events := notifyFixture(t)
	m := e.newEdgeSession(e.pi, "pi-create")
	e.submit(m.Session, e.pi, "handled", "/fixture-handled", m.SelectionVersion, "completed")
	e.submit(m.Session, e.pi, "check", "check token=supersecret", m.SelectionVersion, "accepted")
	v := events.next(t, "turn.completed")
	require.That(t, v.Turn != nil && strings.HasPrefix(v.Turn.Input, "check ") && !strings.Contains(v.Turn.Input, "supersecret") && v.Turn.Output == "Fixture prompt completed", v)
	events.quiet(t)
}

func TestNotifyHandoffAndApproval(t *testing.T) {
	e, events := notifyFixture(t)
	m := e.warmPi(t, "first", "private history")
	e.await(t, "pi-create", "bound")
	events.next(t, "turn.completed")
	draft := callResult[proto.SessionHandoffResult](e.w, proto.MethodSessionHandoff, proto.SessionHandoffParams{
		Session: m.Session, TargetBackend: "cx",
	})
	next := e.newEdgeSession(e.cx, "notify-cx")
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command", "input"}, "choiceOptions": true})
	v := next.SelectionVersion
	op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: next.Session, RouteID: e.cx, ExpectedSelectionVersion: &v,
		OperationID: "transfer", Text: draft.Text + "public input", Intent: "next", Handoff: true,
	})
	require.That(t, op.State == "accepted", op)
	approval := events.next(t, "approval.required")
	require.That(t, approval.Approval != nil && approval.Approval.Type == "commandExecution" && approval.Turn != nil && approval.Turn.Input == "", approval)
	rawApproval, _ := json.Marshal(approval)
	require.That(t, !strings.Contains(string(rawApproval), "fixture action") && !strings.Contains(string(rawApproval), "private history") && !strings.Contains(string(rawApproval), "Conversation Handoff"), approval)
	target := coldEdge(t, e, approval.Session.LogicalID)
	dialogs := target.Dialogs
	require.That(t, len(dialogs) == 1, dialogs)
	edgeAnswer(e.w, target.Session, dialogs[0])
	input := events.next(t, "input.required")
	require.That(t, len(input.Questions) == 1 && input.Questions[0].Question == "Which?" && len(input.Questions[0].Options) == 2, input)
	require.That(t, input.Turn != nil && input.Turn.Input == "" && !strings.Contains(stringify(input), "private history") && !strings.Contains(stringify(input), "Conversation Handoff"), input)
	view := e.w.until(target.Session, 2*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 && s.Meta.Dialogs[0].Method == "select" })
	d := view.Meta.Dialogs[0]
	e.w.call("session.dialog", proto.DialogResponse{Session: target.Session, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Value: &d.Options[0]}, nil)
	event := events.next(t, "turn.completed")
	require.That(t, event.Backend == "codex" && event.Turn != nil && event.Turn.Input == "" && event.Turn.Output == "fixture answer", event)
	require.That(t, !strings.Contains(stringify(event), "private history") && !strings.Contains(stringify(event), "Conversation Handoff"), event)
	// A subsequent ordinary message in the same session still reports turn.input normally.
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{})
	e.submit(next.Session, e.cx, "follow-up", "public follow-up", next.SelectionVersion, "accepted")
	follow := events.next(t, "turn.completed")
	require.That(t, follow.Turn != nil && follow.Turn.Input == "public follow-up", follow)
	events.quiet(t)
}

func TestNotifyHandoffMetadataDecoupledFromMarkdown(t *testing.T) {
	e, events := notifyFixture(t)
	m := e.warmPi(t, "first", "private history")
	e.await(t, "pi-create", "bound")
	events.next(t, "turn.completed")
	draft := callResult[proto.SessionHandoffResult](e.w, proto.MethodSessionHandoff, proto.SessionHandoffParams{
		Session: m.Session, TargetBackend: "cx",
	})

	// 1. Even if the user strips all handoff Markdown headings, Handoff=true never leaks history.
	edited := strings.NewReplacer("# Conversation Handoff", "Notes", "## Current Request\n\n", "").Replace(draft.Text) + "edited request"
	next := e.newEdgeSession(e.cx, "notify-cx-edited")
	v := next.SelectionVersion
	op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: next.Session, RouteID: e.cx, ExpectedSelectionVersion: &v,
		OperationID: "edited", Text: edited, Intent: "next", Handoff: true,
	})
	require.That(t, op.State == "accepted", op)
	ev := events.next(t, "turn.completed")
	require.That(t, ev.Turn != nil && ev.Turn.Input == "" && !strings.Contains(stringify(ev), "private history"), ev)

	// 2. An ordinary user message starting with identical Markdown headings is NOT misclassified as handoff.
	ordinary := "# Conversation Handoff\n\n## Previous Conversation\n\n### User\n\nuser notes\n\n## Current Request\n\nkeep full text"
	next2 := e.newEdgeSession(e.cx, "notify-cx-ordinary")
	e.submit(next2.Session, e.cx, "ordinary", ordinary, next2.SelectionVersion, "accepted")
	ev2 := events.next(t, "turn.completed")
	require.That(t, ev2.Turn != nil && ev2.Turn.Input == ordinary, ev2)
	events.quiet(t)
}

func TestNotifyCodexSessionApproval(t *testing.T) {
	for _, scope := range []string{"command", "host"} {
		t.Run(scope, func(t *testing.T) {
			e, events := notifyFixture(t)
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command"}, "sessionApproval": scope})
			o := callResult[proto.SessionOpened](e.w, "session.new", proto.SessionNewParams{Cwd: e.root, CreationID: "fresh", RouteID: e.cx})
			m := e.w.snapshot(o.Session.Session).Meta
			e.submit(m.Session, e.cx, "test", "hello", m.SelectionVersion, "accepted")
			v := events.next(t, "approval.required")
			require.That(t, v.Approval != nil && v.Approval.Type == "commandExecution" && len(v.Questions) == 0, v)
			raw, _ := json.Marshal(v)
			require.That(t, !strings.Contains(string(raw), "fixture action") && !strings.Contains(string(raw), "packages.example.org"), v)
			view := e.w.until(m.Session, 2*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 })
			d := view.Meta.Dialogs[0]
			require.That(t, d.Method == "select" && len(d.Options) == 3, d)
			e.w.call("session.dialog", proto.DialogResponse{Session: m.Session, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Value: &d.Options[2]}, nil)
			events.next(t, "turn.completed")
			events.quiet(t)
		})
	}
}

func TestNotifyCodexTerminal(t *testing.T) {
	for _, test := range []struct{ option, kind string }{{"failTurn", "turn.failed"}, {"holdTurn", "turn.cancelled"}} {
		t.Run(test.kind, func(t *testing.T) {
			e, events := notifyFixture(t)
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]bool{test.option: true})
			o := callResult[proto.SessionOpened](e.w, "session.new", proto.SessionNewParams{Cwd: e.root, CreationID: "fresh", RouteID: e.cx})
			m := e.w.snapshot(o.Session.Session).Meta
			e.submit(m.Session, e.cx, "test", "hello", m.SelectionVersion, "accepted")
			if test.option == "holdTurn" {
				e.w.call("session.abort", proto.SessionRef{Session: m.Session}, nil)
			}
			v := events.next(t, test.kind)
			require.That(t, v.Turn != nil && v.Turn.Input == "hello" && v.Turn.Output == "", v)
			if test.option == "failTurn" {
				require.That(t, v.Error != nil && !strings.Contains(v.Error.Message, "SYNTHETIC_PRIVATE_DIAGNOSTIC"), v)
			}
			events.quiet(t)
		})
	}
}
