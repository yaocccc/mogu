//go:build linux

package daemon_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/notify"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type notifications chan notify.Event

func notifyFixture(t *testing.T) (edgeFixture, notifications) {
	t.Helper()
	events := make(notifications, 16)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event notify.Event
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Error(err)
			return
		}
		events <- event
	}))
	t.Cleanup(server.Close)
	return edgeBackendFixture(t, false, func(cfg *daemon.Config) {
		cfg.Notify.Webhook = &notify.WebhookConfig{URL: server.URL}
	}), events
}

func (events notifications) next(t *testing.T, kind string) notify.Event {
	t.Helper()
	select {
	case event := <-events:
		require.That(t, event.Event == kind && event.ID != "" && event.Session.CWD != "", event)
		return event
	case <-time.After(4 * time.Second):
		t.Fatal("missing webhook: ", kind)
		return notify.Event{}
	}
}
func (events notifications) quiet(t *testing.T) {
	t.Helper()
	select {
	case event := <-events:
		t.Fatalf("unexpected webhook: %+v", event)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestNotifyBackgroundPi(t *testing.T) {
	e, events := notifyFixture(t)
	m := openEdgePi(e)
	e.submit(m.Session, e.pi, "active", "/fixture-hold", m.SelectionVersion, "accepted")
	e.w.c.CloseNow()
	pid, _ := e.piCalls(t)
	info := proto.SessionInfo{NativeID: strconv.Itoa(pid)}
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
	coldEdge(t, e, first.Session.LogicalID)
	events.quiet(t)
}

func TestNotifyPiQueue(t *testing.T) {
	e, events := notifyFixture(t)
	m := openEdgePi(e)
	e.submit(m.Session, e.pi, "one", "/fixture-hold", m.SelectionVersion, "accepted")
	e.submit(m.Session, e.pi, "two", "second", m.SelectionVersion, "queued")
	pid, _ := e.piCalls(t)
	e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)},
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

func TestNotifyPiTerminalEvidence(t *testing.T) {
	for _, kind := range []string{"failed", "cancelled", "unknown"} {
		t.Run(kind, func(t *testing.T) {
			e, events := notifyFixture(t)
			m := openEdgePi(e)
			e.submit(m.Session, e.pi, "active", "/fixture-hold", m.SelectionVersion, "accepted")
			pid, _ := e.piCalls(t)
			info := proto.SessionInfo{NativeID: strconv.Itoa(pid)}
			switch kind {
			case "cancelled":
				e.w.call("session.abort", proto.SessionRef{Session: m.Session}, nil)
			case "failed":
				e.control(t, info,
					`{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"private diagnostic","content":[]}}`,
					`{"type":"agent_settled"}`)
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
	e, events := notifyFixture(t)
	m := openEdgePi(e)
	e.submit(m.Session, e.pi, "active", "/fixture-hold", m.SelectionVersion, "accepted")
	pid, _ := e.piCalls(t)
	info := proto.SessionInfo{NativeID: strconv.Itoa(pid)}
	const ask = `{"type":"extension_ui_request","method":"input","id":"ask","title":"pi-goui:ask-question:v1","placeholder":"{\"questions\":[{\"question\":\"Which?\",\"multiSelect\":true,\"options\":[\"a\",\"b\"]},{\"question\":\"Why?\"}]}"}`
	e.control(t, info,
		`{"type":"extension_ui_request","method":"input","id":"ui","title":"pi-goui:worker-settings:v1","placeholder":"private"}`,
		ask, ask)
	event := events.next(t, "input.required")
	require.That(t, len(event.Questions) == 2 && event.Questions[0].MultiSelect && len(event.Questions[0].Options) == 2 && event.Questions[1].Question == "Why?", event)
	recoveryPeer(t, e.fixture).snapshot(m.Session)
	events.quiet(t)
}

func TestNotifyPiLegacyPrompt(t *testing.T) {
	e, events := notifyFixture(t)
	w := e.connect(t)
	m := w.create()
	prompt := func(text string) {
		w.call("session.prompt", proto.PromptParams{Session: m.Session, Text: text}, nil)
	}
	prompt("/fixture-handled")
	prompt("check token=supersecret")
	v := events.next(t, "turn.completed")
	require.That(t, v.Turn != nil && strings.HasPrefix(v.Turn.Input, "check ") && !strings.Contains(v.Turn.Input, "supersecret") && v.Turn.Output == "Fixture prompt completed", v)
	events.quiet(t)
}

func TestNotifyHandoffAndApproval(t *testing.T) {
	e, events := notifyFixture(t)
	m := openEdgePi(e)
	e.submit(m.Session, e.pi, "first", "private history", m.SelectionVersion, "accepted")
	e.await(t, "first", "completed")
	events.next(t, "turn.completed")
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command", "input"}, "choiceOptions": true})
	v := e.pick(m.Session, e.cx, m.SelectionVersion)
	e.submit(m.Session, e.cx, "transfer", "public input", v, "accepted")
	approval := events.next(t, "approval.required")
	require.That(t, approval.Approval != nil && approval.Approval.Type == "commandExecution" && approval.Turn != nil && approval.Turn.Input == "public input", approval)
	raw, _ := json.Marshal(approval)
	require.That(t, !strings.Contains(string(raw), "fixture action"), approval)
	target := coldEdge(t, e, approval.Session.LogicalID)
	dialogs := target.Dialogs
	require.That(t, len(dialogs) == 1, dialogs)
	edgeAnswer(e.w, target.Session, dialogs[0])
	input := events.next(t, "input.required")
	require.That(t, len(input.Questions) == 1 && input.Questions[0].Question == "Which?" && len(input.Questions[0].Options) == 2, input)
	view := e.w.until(target.Session, 2*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 && s.Meta.Dialogs[0].Method == "select" })
	d := view.Meta.Dialogs[0]
	e.w.call("session.dialog", proto.DialogResponse{Session: target.Session, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Value: &d.Options[0]}, nil)
	event := events.next(t, "turn.completed")
	require.That(t, event.Backend == "codex" && event.Turn != nil && event.Turn.Input == "public input" && event.Turn.Output == "fixture answer", event)
	events.quiet(t)
}

func TestNotifyCodexSessionApproval(t *testing.T) {
	for _, scope := range []string{"command", "host"} {
		t.Run(scope, func(t *testing.T) {
			e, events := notifyFixture(t)
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command"}, "sessionApproval": scope})
			var o proto.SessionOpened
			e.w.call("session.new", proto.SessionNewParams{Cwd: e.root, CreationID: "fresh", RouteID: e.cx}, &o)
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
			var o proto.SessionOpened
			e.w.call("session.new", proto.SessionNewParams{Cwd: e.root, CreationID: "fresh", RouteID: e.cx}, &o)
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
