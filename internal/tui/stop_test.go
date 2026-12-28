package tui

import (
	"encoding/json"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

func TestStopRequestFrames(t *testing.T) {
	for _, tc := range []struct {
		name, pending, pendingState, pendingReason, local, localState, wantOp string
		epoch                                                                 uint64
	}{
		{"snapshot", "a", "accepted", "", "", "", "a", 4},
		{"receipt", "", "", "", "a", "accepted", "a", 0},
		{"same operation", "a", "accepted", "", "a", "accepted", "a", 4},
		{"ambiguous", "a", "accepted", "", "b", "accepted", "", 4},
		{"snapshot send_attempting", "a", "send_attempting", "", "", "", "a", 4},
		{"local send_attempting", "", "", "", "a", "send_attempting", "a", 4},
		{"same op send_attempting and accepted", "a", "send_attempting", "", "a", "accepted", "a", 4},
		{"prefer accepted over attempt", "a", "send_attempting", "", "b", "accepted", "b", 4},
		{"concurrent send_attempting preserves accepted target", "a", "accepted", "", "b", "send_attempting", "a", 4},
		{"terminal_unknown excluded", "a", "accepted", "terminal_unknown", "", "", "", 4},
		{"terminal_unknown preserved over unordered local", "a", "accepted", "terminal_unknown", "a", "send_attempting", "", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, d := modelFixture(t)
			x := m.cur
			x.session, x.snapshot.Meta.BindingEpoch = "h", tc.epoch
			x.snapshot.Meta.PendingOperations = []proto.OperationStatus{{OperationID: "registered", State: "registered"}}
			if tc.pending != "" {
				x.snapshot.Meta.PendingOperations = append(x.snapshot.Meta.PendingOperations, proto.OperationStatus{OperationID: tc.pending, State: tc.pendingState, Reason: tc.pendingReason})
			}
			if tc.local != "" {
				x.operations = map[string]proto.OperationStatus{tc.local: {OperationID: tc.local, State: tc.localState}}
			}
			abort, close := m.abort(), m.stopSession("h", true)
			x.snapshot.Meta.BindingEpoch++ // params belong to the keypress, not the subsequent send.
			for _, f := range []proto.Frame{sendStop(t, m, d, abort, proto.MethodSessionAbort), sendStop(t, m, d, close, proto.MethodSessionClose)} {
				var p map[string]any
				require.NoError(t, json.Unmarshal(f.Params, &p))
				require.That(t, p["session"] == "h", p)
				if epoch, ok := p["bindingEpoch"]; ok != (tc.epoch != 0) || ok && epoch != float64(tc.epoch) {
					t.Fatal(p)
				}
				want := tc.wantOp
				if f.Method == proto.MethodSessionClose {
					want = ""
					require.That(t, p["force"] == true, p)
				}
				if op, ok := p["operation"]; ok != (want != "") || ok && op != want {
					t.Fatal(p)
				}
			}
		})
	}
}

func TestAbortDraftBelongsToInitiatingEditor(t *testing.T) {
	for _, mode := range []string{"empty", "background", "rebound", "reopened", "nothing"} {
		t.Run(mode, func(t *testing.T) {
			m, d := modelFixture(t)
			x := m.cur
			x.session, x.ready, x.epoch = "h", true, 3
			x.snapshot.Meta.Busy, x.snapshot.Meta.BindingEpoch = true, x.epoch
			x.images = []view.Image{{MimeType: "image/png", Data: "AQID"}}
			result := proto.SessionAbortResult{Draft: "\x1b[31mone\x1b[0m\x00\n\ntwo"}
			d.on(proto.MethodSessionAbort, func(proto.Frame) (any, *proto.Error) { return result, nil })
			cmd := m.update(key(tea.KeyEscape))
			want := "one\n\ntwo"
			if mode != "empty" {
				x.setDraft("typed while stopping")
				x.handoffDraft = true
				want = x.editor.Value()
			}
			switch mode {
			case "background":
				m.cur = m.addTab(x.cwd)
				m.cur.setDraft("other")
				want = "one\n\ntwo\n\n" + want
			case "rebound":
				x.epoch++
			case "reopened":
				x.session = ""
				m.cur = m.addTab(x.cwd)
				m.cur.session = "h"
				m.cur.epoch = x.epoch
				m.cur.setDraft("other")
			case "nothing":
				result.Draft = ""
			}
			sendStop(t, m, d, cmd, proto.MethodSessionAbort)
			require.That(t, x.editor.Value() == want && x.handoffDraft == (mode != "empty"), x.editor.Value(), x.handoffDraft)
			require.That(t, len(x.images) == 1 && x.images[0].Data == "AQID", x.images)
			if m.cur != x {
				require.That(t, m.cur.editor.Value() == "other", m.cur.editor.Value())
			}
			noRequest(t, d)
		})
	}
}

func TestStaleStopLeavesInputAlone(t *testing.T) {
	for _, tc := range []struct{ method, reason string }{
		{proto.MethodSessionAbort, "stale_operation"}, {proto.MethodSessionAbort, "stale_binding"}, {proto.MethodSessionClose, "stale_binding"},
	} {
		for lang, want := range map[i18n.Language]string{i18n.English: "Run changed; nothing was stopped", i18n.Chinese: "运行已变化，未停止任何内容"} {
			m, d := modelFixture(t)
			m.opts.Theme.Language, m.cur.session = lang, "h"
			m.cur.editor.SetValue("draft")
			m.cur.operations = map[string]proto.OperationStatus{"q": {State: "registered"}}
			d.on(tc.method, func(proto.Frame) (any, *proto.Error) {
				return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: tc.reason}
			})
			cmd := m.abort()
			if tc.method == proto.MethodSessionClose {
				cmd = m.stopSession("h", true)
			}
			sendStop(t, m, d, cmd, tc.method)
			require.Thatf(t, m.toast.text == want && m.cur.editor.Value() == "draft" && m.cur.operations["q"].State == "registered", "%s: toast=%q draft=%q operations=%v", tc.reason, m.toast.text, m.cur.editor.Value(), m.cur.operations)
			noRequest(t, d)
		}
	}
}

func sendStop(t *testing.T, m *Model, d *fakeDaemon, cmd tea.Cmd, method string) proto.Frame {
	t.Helper()
	drain(t, m, cmd)
	return expect(t, d, method, nil)
}
