//go:build linux

package daemon_test

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func (p *piScenarioRun) controlSettled(user, messages int) func(proto.Snapshot) bool {
	return func(s proto.Snapshot) bool {
		return len(s.Items) >= messages && p.historyReady(s, user, messages)
	}
}

func checkControllerPending(p *piScenarioRun, m proto.SessionMeta, want ...proto.OperationStatus) {
	p.t.Helper()
	require.That(p.t, len(m.PendingOperations) == len(want), m.PendingOperations, want)
	for _, op := range want {
		require.That(p.t, slices.Contains(m.PendingOperations, op), m.PendingOperations, op)
	}
}

func (p *piScenarioRun) busyDialog() {
	p.hold()
	p.emit(`{"type":"extension_ui_request","id":"approval","method":"confirm","title":"Keep working?"}`)
	p.emit(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Checking approval"}}`)
	pending := p.check("approval shown", func(s proto.Snapshot) bool {
		return len(s.Items) > 0 && s.Items[len(s.Items)-1].Text == "Checking approval"
	}).Meta
	run := controllerReply[proto.OperationStatus](p, proto.MethodSessionSubmit)
	checkControllerPending(p, pending, run)
	require.That(p.t, len(pending.Dialogs) == 1 && pending.Status == proto.StatusWaiting, pending)
	d := pending.Dialogs[0]
	require.That(p.t, d.Method == "confirm" && d.ID != "" && d.BindingEpoch == pending.BindingEpoch, d)

	// Rejecting a prompt must neither answer nor revoke an approval.
	requireSubmitBusy(p.w, localInput(pending, p.pi, "later", "must not send"))
	p.emit(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Approval checked"}]}}`)
	after := p.check("submit rejected", func(s proto.Snapshot) bool {
		return len(s.Items) > 0 && s.Items[len(s.Items)-1].Text == "Approval checked"
	}).Meta
	require.That(p.t, after.Status == proto.StatusWaiting && len(after.Dialogs) == 1 &&
		after.Dialogs[0].ID == d.ID && after.Dialogs[0].BindingEpoch == d.BindingEpoch, after)
	checkControllerPending(p, after, run)

	yes := true
	answer := proto.DialogResponse{Session: p.h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Confirmed: &yes}
	err := p.call(proto.MethodSessionDialog, answer, nil)
	require.That(p.t, err == nil, err)
	// A second subscriber cannot answer it again. Verify removal before
	// settlement, so run teardown cannot masquerade as a successful answer.
	p.observer.fails(proto.CodeNotFound, proto.MethodSessionDialog, answer)
	approved := p.check("approval removed", func(s proto.Snapshot) bool {
		return s.Meta.Status == proto.StatusWorking && len(s.Meta.Dialogs) == 0
	})
	checkControllerPending(p, approved.Meta, run)
	p.emit(`{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")

	settled := p.check("approval settled", p.controlSettled(1, 2)).Meta
	require.That(p.t, len(settled.Dialogs)+len(settled.PendingOperations) == 0, settled)
	var calls []string
	for _, row := range edgeRows(p.t, filepath.Join(p.root, "wire.jsonl")) {
		c, _ := row["command"].(map[string]any)
		switch c["type"] {
		case "prompt":
			_, streaming := c["streamingBehavior"]
			require.That(p.t, !streaming, c)
			calls = append(calls, c["message"].(string))
		case "extension_ui_response":
			require.That(p.t, c["id"] == "approval" && c["confirmed"] == true, c)
			calls = append(calls, "confirmed")
		}
	}
	want := []string{"/controller-hold", "confirmed"}
	require.That(p.t, slices.Equal(calls, want), calls, want)
}

func (p *piScenarioRun) abort() {
	p.hold()
	in := localInput(p.view.Meta, p.pi, "adjust", "adjust course")
	delivered := p.local(in)
	checkControllerAck(p, delivered, "completed")
	require.That(p.t, delivered.OperationID == in.OperationID, delivered)
	running := p.check("before abort", func(s proto.Snapshot) bool {
		return s.Meta.Busy && s.Meta.Working.Active && len(s.Meta.PendingOperations) == 1
	})
	checkControllerPending(p, running.Meta, controllerReply[proto.OperationStatus](p, proto.MethodSessionSubmit))
	err := p.call(proto.MethodSessionAbort, proto.SessionRef{Session: p.h, Operation: "run", BindingEpoch: &running.Meta.BindingEpoch}, nil)
	require.That(p.t, err == nil && len(p.journal("abort")) == 1, err, p.journal("abort"))
	p.awaitOp("run", "failed")
	settled := p.check("abort settled", p.controlSettled(1, 1)).Meta
	checkControllerPending(p, settled)
	require.That(p.t, p.op(in.OperationID) == delivered && p.local(in) == delivered, "abort changed delivery receipt")
	p.requirePiDelivery(p.t, []string{"/controller-hold", in.Text}, 1)
}

func (p *piScenarioRun) failure() {
	p.hold()
	p.emit(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Partial reply"}],"stopReason":"error","errorMessage":"fixture failure"}}`)
	// Hold the terminal edge until the live error is visible. History readback
	// can replace it with the persisted message, including its diagnostic.
	live := p.check("failure reported", func(s proto.Snapshot) bool {
		for _, item := range s.Items {
			if item.Text == "Partial reply" {
				return true
			}
		}
		return false
	})
	require.That(p.t, live.Meta.Busy && live.Meta.Working.Active, "live failure settled before agent_end")
	checkControllerPending(p, live.Meta, controllerReply[proto.OperationStatus](p, proto.MethodSessionSubmit))
	if !slices.ContainsFunc(live.Items, func(i view.Item) bool {
		return i.Role == "assistant" && i.Text == "Partial reply" && i.Error
	}) {
		p.t.Error("partial reply missing live error marker before agent_end")
	}
	checkDiagnostic := func(s proto.Snapshot) {
		p.t.Helper()
		if len(s.Items) != 3 || !s.Items[1].Error || s.Items[1].Text != "Partial reply" ||
			s.Items[2].Role != "assistant" || !s.Items[2].Error || s.Items[2].MessageIndex != 2 ||
			!strings.HasSuffix(s.Items[2].ID, "/error") || s.Items[2].Text != publicFailure {
			p.t.Error("missing partial reply or safe assistant failure diagnostic")
		}
		if strings.Contains(stringify(s), "fixture failure") || strings.Contains(stringify(p.changes), "fixture failure") {
			p.t.Error("native diagnostic exposed in snapshot or patch")
		}
	}
	checkDiagnostic(live)
	p.emit(`{"type":"agent_end"}`, `{"type":"agent_settled"}`)
	p.awaitOp("run", "failed")
	settled := p.check("failure settled", p.controlSettled(1, 2))
	checkDiagnostic(settled)
	require.That(p.t, len(live.Items) == 3 && len(settled.Items) == 3 && live.Items[1].ID == settled.Items[1].ID &&
		live.Items[2].ID == settled.Items[2].ID, "failure readback changed partial reply or diagnostic identity")
}

func (p *piScenarioRun) dialogs() {
	p.hold()
	p.emit(`{"type":"extension_ui_request","id":"approval","method":"confirm","title":"Continue?","message":"Approve this step"}`)
	approval := p.check("approval pending", func(s proto.Snapshot) bool {
		return len(s.Meta.Dialogs) == 1 && s.Meta.Dialogs[0].Method == "confirm"
	}).Meta.Dialogs[0]
	yes := true
	err := p.call(proto.MethodSessionDialog, proto.DialogResponse{Session: p.h, Dialog: approval.ID, BindingEpoch: &approval.BindingEpoch, Confirmed: &yes}, nil)
	require.That(p.t, err == nil, err)

	p.check("confirm removed", func(s proto.Snapshot) bool { return s.Meta.Status == proto.StatusWorking && len(s.Meta.Dialogs) == 0 })
	p.emit(`{"type":"extension_ui_request","id":"name","method":"input","title":"Your name?","placeholder":"type here"}`)
	input := p.check("input pending", func(s proto.Snapshot) bool {
		return len(s.Meta.Dialogs) == 1 && s.Meta.Dialogs[0].Method == "input"
	}).Meta.Dialogs[0]
	name := "Ada"
	err = p.call(proto.MethodSessionDialog, proto.DialogResponse{Session: p.h, Dialog: input.ID, BindingEpoch: &input.BindingEpoch, Value: &name}, nil)
	require.That(p.t, err == nil, err)
	p.check("input removed", func(s proto.Snapshot) bool { return s.Meta.Status == proto.StatusWorking && len(s.Meta.Dialogs) == 0 })
	p.emit(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Dialogs complete"}]}}`, `{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")
	p.check("dialogs settled", p.controlSettled(1, 2))
	answers := p.journal("extension_ui_response")
	require.That(p.t, len(answers) == 2 && answers[0]["id"] == "approval" && answers[0]["confirmed"] == true &&
		answers[1]["id"] == "name" && answers[1]["value"] == "Ada", answers)
}
