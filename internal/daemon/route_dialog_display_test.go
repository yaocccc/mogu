package daemon_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiPendingDialogLifetime(t *testing.T) {
	t.Parallel()
	for index, path := range []string{"first", "secondary"} {
		for _, end := range []string{"abort", "settle"} {
			t.Run(path+"/"+end, func(t *testing.T) {
				p := piScenarioFixture(t, "Dialogs", index)
				p.hold()
				request := `{"type":"extension_ui_request","id":"repeat","method":"confirm","title":"Approve?"}`
				ask := func(label string) proto.Dialog {
					p.emit(request)
					return p.check(label, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta.Dialogs[0]
				}
				d := ask("first")
				state := "completed"
				if end == "abort" {
					state = "failed"
					p.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: p.h, BindingEpoch: &d.BindingEpoch}, nil)
				} else {
					p.emit(`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"settled"}]}}`, `{"type":"agent_settled"}`)
				}
				p.check("removed", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 0 })
				p.awaitOp("run", state)
				stale := proto.DialogResponse{Session: p.h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Confirmed: new(true)}
				p.observer.fails(proto.CodeNotFound, proto.MethodSessionDialog, stale)
				op, err := p.submit("next-run", "next", "/controller-hold")
				require.That(t, err == nil && op.State == "accepted", op, err)
				fresh := ask("second")
				require.That(t, fresh.ID != "" && fresh.ID != d.ID && fresh.BindingEpoch == d.BindingEpoch)
				p.observer.fails(proto.CodeNotFound, proto.MethodSessionDialog, stale)
				require.That(t, len(p.journal("extension_ui_response")) == 0, "stale approval reached Pi")
				p.w.call(proto.MethodSessionDialog, proto.DialogResponse{Session: p.h, Dialog: fresh.ID, BindingEpoch: &fresh.BindingEpoch, Confirmed: new(false)}, nil)
				p.emit(`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"settled"}]}}`, `{"type":"agent_settled"}`)
				p.awaitOp("next-run", "completed")
				replies := p.journal("extension_ui_response")
				require.That(t, len(replies) == 1 && replies[0]["id"] == "repeat" && replies[0]["confirmed"] == false, replies)
			})
		}
	}
}

func TestPiHiddenPendingApprovalWire(t *testing.T) {
	t.Parallel()
	for index, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			p := piScenarioFixture(t, "Dialogs", index)
			p.hold()
			request := `{"type":"extension_ui_request","id":"hidden-confirm","method":"confirm","title":"Approve?"}`
			p.emit(request)
			pending := p.check("pending", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta
			d := pending.Dialogs[0]
			require.That(t, d.ID != "" && d.ID != "hidden-confirm" && d.BindingEpoch != 0, d)
			p.observer.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: pending.LogicalID}, nil)
			hidden := p.check("hidden", func(s proto.Snapshot) bool { return s.Meta.Hidden }).Meta
			require.That(t, len(hidden.Dialogs) == 1 && hidden.Dialogs[0].ID == d.ID && hidden.Dialogs[0].BindingEpoch == d.BindingEpoch, hidden.Dialogs)

			answer := proto.DialogResponse{Session: p.h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Confirmed: new(true)}
			p.w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: p.h}, nil)
			unsub := p.call(proto.MethodSessionDialog, answer, nil)
			stale := answer
			stale.BindingEpoch = new(d.BindingEpoch + 1)
			wrongEpoch := p.observer.wait(p.observer.send(proto.MethodSessionDialog, stale), nil)
			require.That(t, len(p.journal("extension_ui_response")) == 0)
			p.observer.call(proto.MethodSessionDialog, answer, nil)
			require.That(t, unsub != nil && unsub.Code == proto.CodeUnavailable && unsub.Reason == "subscription_required", unsub)
			require.That(t, wrongEpoch != nil && wrongEpoch.Code == proto.CodeUnavailable && wrongEpoch.Reason == "stale_binding", wrongEpoch)
			p.check("removed", func(s proto.Snapshot) bool { return s.Meta.Hidden && len(s.Meta.Dialogs) == 0 })
			p.w.fails(proto.CodeNotFound, proto.MethodSessionDialog, answer)

			// Reusing the native ID must not revive the original subscriber's token.
			p.emit(request)
			next := p.check("reused", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta
			require.That(t, next.Hidden && next.Dialogs[0].ID != "" && next.Dialogs[0].ID != d.ID, next.Dialogs)
			p.observer.fails(proto.CodeNotFound, proto.MethodSessionDialog, answer)
			p.emit(`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"settled"}]}}`, `{"type":"agent_settled"}`)
			p.awaitOp("run", "completed")
			replies := p.journal("extension_ui_response")
			require.That(t, len(replies) == 1 && replies[0]["id"] == "hidden-confirm" && replies[0]["confirmed"] == true, replies)
		})
	}
}

func TestPiDialogDisplayWire(t *testing.T) {
	t.Parallel()
	for i, name := range []string{"first", "secondary"} {
		t.Run(name, func(t *testing.T) { testPiDialogDisplay(t, i) })
	}
}

func testPiDialogDisplay(t *testing.T, path int) {
	p := piScenarioFixture(t, "Dialogs", path)
	p.hold()
	p.emit(`{"type":"extension_ui_request","id":"native","method":"confirm","title":"Continue?","message":"Approve this step","token":"private"}`)
	d := p.check("pending", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta.Dialogs[0]
	var display map[string]string
	require.NoError(t, json.Unmarshal(d.Raw, &display))
	require.That(t, len(display) == 4 && display["type"] == "extension_ui_request" && display["id"] == "" &&
		display["method"] == "confirm" && display["title"] == "Continue?" && display["message"] == "Approve this step", display)
	require.That(t, d.ID != "" && d.ID != "native" && d.BindingEpoch != 0, d.ID, d.BindingEpoch)

	// The original id is private to the adapter, never a capability to answer.
	no := false
	answer := proto.DialogResponse{Session: p.h, Dialog: "native", BindingEpoch: &d.BindingEpoch, Confirmed: &no}
	p.w.fails(proto.CodeNotFound, proto.MethodSessionDialog, answer)
	answer.Dialog = d.ID
	p.w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: p.h}, nil)
	err := p.w.wait(p.w.send(proto.MethodSessionDialog, answer), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "subscription_required", err)
	require.That(t, len(p.journal("extension_ui_response")) == 0)
	pending := p.w.snapshot(p.h).Meta.Dialogs
	require.That(t, len(pending) == 1 && pending[0].ID == d.ID, pending)
	p.w.call(proto.MethodSessionDialog, answer, nil)
	p.w.fails(proto.CodeNotFound, proto.MethodSessionDialog, answer)
	p.check("removed", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 0 })

	// Same writer and native ID, but a new decision. The other subscriber
	// still holds the first token and must not consume the second request.
	p.emit(`{"type":"extension_ui_request","id":"native","method":"confirm","title":"Again?"}`)
	next := p.check("reused", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta.Dialogs[0]
	require.That(t, next.ID != "" && next.ID != "native" && next.ID != d.ID && next.BindingEpoch == d.BindingEpoch, next)
	p.observer.fails(proto.CodeNotFound, proto.MethodSessionDialog, answer)
	waitFor(t, 5*time.Second, "first native response only", func() bool {
		return len(p.journal("extension_ui_response")) == 1
	})
	answer.Dialog, answer.Confirmed = next.ID, new(true)
	p.observer.call(proto.MethodSessionDialog, answer, nil)
	p.emit(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Done"}]}}`, `{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")
	answers := p.journal("extension_ui_response")
	require.That(t, len(answers) == 2 && answers[0]["id"] == "native" && answers[0]["confirmed"] == false &&
		answers[1]["id"] == "native" && answers[1]["confirmed"] == true, answers)
	_, inputs := p.piCalls(t)
	require.That(t, len(inputs) == 1 && inputs[0] == "/controller-hold", inputs)
}
