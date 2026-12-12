package tui

import (
	"encoding/json"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func TestStopRequestFrames(t *testing.T) {
	for _, tc := range []struct {
		name, pending, local, wantOp string
		routes                       bool
		epoch                        uint64
	}{
		{"snapshot", "a", "", "a", true, 4},
		{"receipt", "", "a", "a", true, 0},
		{"same operation", "a", "a", "a", true, 4},
		{"ambiguous", "a", "b", "", true, 4},
		{"legacy", "a", "a", "", false, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, d := modelFixture(t)
			x := m.cur
			m.routes, x.session, x.snapshot.Meta.BindingEpoch = tc.routes, "h", tc.epoch
			x.snapshot.Meta.PendingOperations = []proto.OperationStatus{{OperationID: "queued", State: "queued"}}
			if tc.pending != "" {
				x.snapshot.Meta.PendingOperations = append(x.snapshot.Meta.PendingOperations, proto.OperationStatus{OperationID: tc.pending, State: "accepted"})
			}
			if tc.local != "" {
				x.operations = map[string]proto.OperationStatus{tc.local: {OperationID: tc.local, State: "accepted"}}
			}
			abort, close := m.abort(), m.stopSession("h", true)
			x.snapshot.Meta.BindingEpoch++ // params belong to the keypress, not the subsequent send.
			for _, f := range []proto.Frame{sendStop(t, m, d, abort, proto.MethodSessionAbort), sendStop(t, m, d, close, proto.MethodSessionClose)} {
				var p map[string]any
				if err := json.Unmarshal(f.Params, &p); err != nil {
					t.Fatal(err)
				}
				if p["session"] != "h" {
					t.Fatal(p)
				}
				if epoch, ok := p["bindingEpoch"]; ok != (tc.routes && tc.epoch != 0) || ok && epoch != float64(tc.epoch) {
					t.Fatal(p)
				}
				want := tc.wantOp
				if f.Method == proto.MethodSessionClose {
					want = ""
					if p["force"] != true {
						t.Fatal(p)
					}
				}
				if op, ok := p["operation"]; ok != (want != "") || ok && op != want {
					t.Fatal(p)
				}
			}
		})
	}
}

func TestStaleStopLeavesInputAlone(t *testing.T) {
	for _, tc := range []struct{ method, reason string }{
		{proto.MethodSessionAbort, "stale_operation"}, {proto.MethodSessionAbort, "stale_binding"}, {proto.MethodSessionClose, "stale_binding"},
	} {
		for lang, want := range map[i18n.Language]string{i18n.English: "Run changed; nothing was stopped", i18n.Chinese: "运行已变化，未停止任何内容"} {
			m, d := modelFixture(t)
			m.opts.Theme.Language, m.routes, m.cur.session = lang, true, "h"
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
			if m.toast.text != want || m.cur.editor.Value() != "draft" || m.cur.operations["q"].State != "queued" {
				t.Fatalf("%s: toast=%q draft=%q operations=%v", tc.reason, m.toast.text, m.cur.editor.Value(), m.cur.operations)
			}
			noRequest(t, d)
		}
	}
}

func sendStop(t *testing.T, m *Model, d *fakeDaemon, cmd tea.Cmd, method string) proto.Frame {
	t.Helper()
	drain(t, m, cmd)
	return expect(t, d, method, nil)
}
