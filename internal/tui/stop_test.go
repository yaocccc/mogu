package tui

import (
	"encoding/json"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func TestStopRequestFrames(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, pending, pendingState, pendingReason, local, localState, localIntent, wantOp string
		epoch                                                                              uint64
	}{
		{"snapshot", "a", "accepted", "", "", "", "", "a", 4},
		{"receipt", "", "", "", "a", "accepted", "", "a", 0},
		{"same operation", "a", "accepted", "", "a", "accepted", "", "a", 4},
		{"ambiguous", "a", "accepted", "", "b", "accepted", "", "", 4},
		{"snapshot send_attempting", "a", "send_attempting", "", "", "", "", "a", 4},
		{"local send_attempting", "", "", "", "a", "send_attempting", "", "a", 4},
		{"same op send_attempting and accepted", "a", "send_attempting", "", "a", "accepted", "", "a", 4},
		{"ambiguous send_attempting and accepted", "a", "send_attempting", "", "b", "accepted", "", "", 4},
		{"steer send_attempting preserves accepted target", "a", "accepted", "", "b", "send_attempting", "steer", "a", 4},
		{"terminal_unknown excluded", "a", "accepted", "terminal_unknown", "", "", "", "", 4},
		{"terminal_unknown preserved over unordered local", "a", "accepted", "terminal_unknown", "a", "send_attempting", "", "", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, d := modelFixture(t)
			x := m.cur
			x.session, x.snapshot.Meta.BindingEpoch = "h", tc.epoch
			x.snapshot.Meta.PendingOperations = []proto.OperationStatus{{OperationID: "queued", State: "queued"}}
			if tc.pending != "" {
				x.snapshot.Meta.PendingOperations = append(x.snapshot.Meta.PendingOperations, proto.OperationStatus{OperationID: tc.pending, State: tc.pendingState, Reason: tc.pendingReason})
			}
			if tc.local != "" {
				x.operations = map[string]proto.OperationStatus{tc.local: {OperationID: tc.local, State: tc.localState, Intent: tc.localIntent}}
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

func TestStaleStopLeavesInputAlone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ method, reason string }{
		{proto.MethodSessionAbort, "stale_operation"}, {proto.MethodSessionAbort, "stale_binding"}, {proto.MethodSessionClose, "stale_binding"},
	} {
		for lang, want := range map[i18n.Language]string{i18n.English: "Run changed; nothing was stopped", i18n.Chinese: "运行已变化，未停止任何内容"} {
			m, d := modelFixture(t)
			m.opts.Theme.Language, m.cur.session = lang, "h"
			m.cur.editor.SetValue("draft")
			m.cur.operations = map[string]proto.OperationStatus{"q": {State: "queued"}}
			d.on(tc.method, func(proto.Frame) (any, *proto.Error) {
				return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: tc.reason}
			})
			cmd := m.abort()
			if tc.method == proto.MethodSessionClose {
				cmd = m.stopSession("h", true)
			}
			sendStop(t, m, d, cmd, tc.method)
			require.Thatf(t, m.toast.text == want && m.cur.editor.Value() == "draft" && m.cur.operations["q"].State == "queued", "%s: toast=%q draft=%q operations=%v", tc.reason, m.toast.text, m.cur.editor.Value(), m.cur.operations)
			noQueuedRequest(t, d)
		}
	}
}

func sendStop(t *testing.T, m *Model, d *fakeDaemon, cmd tea.Cmd, method string) proto.Frame {
	t.Helper()
	drain(t, m, cmd)
	return expect(t, d, method, nil)
}
