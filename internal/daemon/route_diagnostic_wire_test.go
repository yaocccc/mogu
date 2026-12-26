//go:build linux

package daemon_test

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

const publicFailure = "Assistant response failed. The reply may be incomplete."

func TestPiDiagnosticWire(t *testing.T) {
	for index, name := range []string{"first", "secondary"} {
		t.Run(name, func(t *testing.T) {
			var diagnostics bytes.Buffer
			prior := log.Writer()
			log.SetOutput(&diagnostics)
			t.Cleanup(func() {
				log.SetOutput(prior)
				checkDiagnosticLeaks(t, "daemon log", diagnostics.String())
			})
			p := piScenarioFixture(t, "Diagnostic", index)
			p.hold()
			const failed = `{"role":"assistant","timestamp":5,"content":[{"type":"text","text":"Partial reply"}],"stopReason":"error","errorMessage":"private-response-body: Bearer synthetic-pi-key"}`
			p.emit(
				`{"type":"message_end","message":{"role":"user","content":"errorMessage: user example"}}`,
				`{"type":"message_end","message":{"role":"assistant","stopReason":"toolUse","content":[{"type":"toolCall","id":"read/error","name":"read","arguments":{}}]}}`,
				`{"type":"message_end","message":{"role":"toolResult","toolCallId":"read/error","toolName":"read","isError":false,"content":"Error: public tool output"}}`,
				`{"type":"extension_ui_request","method":"notify","notifyType":"error","message":"private-extension-body"}`,
				`{"type":"message_update","assistantMessageEvent":{"type":"error","error":`+failed+`}}`,
			)
			check := func(label string, ready func(proto.Snapshot) bool) proto.Snapshot {
				t.Helper()
				s := p.check(label, ready)
				checkDiagnosticLeaks(t, label+" patches", stringify(p.changes))
				checkDiagnosticLeaks(t, label+" snapshot", stringify(s))
				if len(s.Items) != 5 || s.Items[1].Role != "user" || s.Items[1].Text != "errorMessage: user example" ||
					s.Items[2].Role != "tool" || !s.Items[2].HasResult || s.Items[2].Error || s.Items[2].Text != "Error: public tool output" ||
					s.Items[3].Text != "Partial reply" || !s.Items[3].Error || s.Items[4].Role != "assistant" || !s.Items[4].Error || s.Items[4].Text != publicFailure {
					t.Errorf("%s: expected user, tool output, partial text and safe diagnostic; got %d rows", label, len(s.Items))
				}
				return s
			}
			update := check("update", piScenarioText("Partial reply"))
			require.That(t, update.Meta.Busy, "diagnostic settled the active turn")
			// The final diagnostic can be identical to the partial projection.
			p.emit(`{"type":"message_end","message":`+failed+`}`,
				`{"type":"extension_ui_request","method":"setStatus","statusKey":"fence","statusText":"failed"}`)
			check("failed", func(s proto.Snapshot) bool { return s.Meta.Statuses["fence"] == "failed" && s.Meta.Busy })
			file := p.writerFile()
			before, err := os.ReadFile(file)
			require.NoError(t, err)
			require.That(t, bytes.Contains(before, []byte("private-response-body: Bearer synthetic-pi-key")), "missing native failure")
			p.emit(`{"type":"agent_end"}`, `{"type":"agent_settled"}`)
			op := p.awaitOp("run", "failed")
			require.That(t, op.Reason == "turn_failed", "wrong failure receipt")
			final := check("settled", p.controlSettled(1, 5))

			// Evict both readers so the next subscription must project native history.
			p.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h}, nil)
			for _, w := range []*wire{p.observer, p.w} {
				w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: p.h}, nil)
			}
			opened := callResult[proto.SessionOpened](p.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: final.Meta.LogicalID})
			require.That(t, opened.Session.Session != p.h, "cached handle")
			checkDiagnosticLeaks(t, "cold subscription", string(p.watch(opened.Session.Session)))
			check("cold", func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold })
			after, err := os.ReadFile(file)
			require.NoError(t, err)
			require.That(t, bytes.Equal(before, after), "readback changed native history")

			// Unlike the replay peer, the request peer retains every push, including notices.
			checkDiagnosticLeaks(t, "wire replies", stringify(p.out))
			var notified bool
			for _, f := range p.w.events {
				checkDiagnosticLeaks(t, f.Event, string(f.Data))
				if f.Event == proto.EventSessionNotify {
					var n proto.Notify
					require.NoError(t, json.Unmarshal(f.Data, &n))
					notified = notified || n.Level == "error" && n.Message == publicFailure
				}
			}
			if index == 0 && !notified {
				t.Error("missing safe direct failure notification")
			}
		})
	}
}

func checkDiagnosticLeaks(t *testing.T, where, data string) {
	t.Helper()
	for _, marker := range []string{"private-response-body", "synthetic-pi-key", "private-extension-body"} {
		if strings.Contains(data, marker) {
			t.Errorf("%s exposed native error data", where)
			return
		}
	}
}
