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

func (p *piScenarioRun) queues() {
	p.hold()
	later, err := p.submit("later", "next", "daemon next")
	require.That(p.t, err == nil && later.OperationID == "later", err, later)
	checkControllerAck(p, later, "next", "queued")

	// Cancelling a pending message must not answer or revoke an approval.
	p.emit(`{"type":"extension_ui_request","id":"queue-approval","method":"confirm","title":"Keep working?"}`)
	p.emit(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Checking queues"}}`)
	queued := p.check("queues submitted", func(s proto.Snapshot) bool {
		return len(s.Items) > 0 && s.Items[len(s.Items)-1].Text == "Checking queues"
	}).Meta
	run := controllerReply[proto.OperationStatus](p, proto.MethodSessionSubmit)
	checkControllerPending(p, queued, run, later)
	require.That(p.t, queued.QueuedPreviews["later"].Text == "daemon next" &&
		len(queued.Dialogs) == 1 && queued.Status == proto.StatusWaiting, queued)
	d := queued.Dialogs[0]
	require.That(p.t, d.Method == "confirm" && d.ID != "" && d.BindingEpoch == queued.BindingEpoch, d)

	var cancelled proto.OperationStatus
	err = p.call(proto.MethodSessionCancelPending, proto.OperationRef{Session: p.h, OperationID: "later"}, &cancelled)
	require.That(p.t, err == nil, err)
	checkControllerEnd(p, later, cancelled, "cancelled", "")
	p.emit(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Queues checked"}]}}`)
	after := p.check("cancel next", func(s proto.Snapshot) bool {
		return len(s.Items) > 0 && s.Items[len(s.Items)-1].Text == "Queues checked"
	}).Meta
	require.That(p.t, len(after.QueuedPreviews) == 0 && after.Status == proto.StatusWaiting &&
		len(after.Dialogs) == 1 && after.Dialogs[0].ID == d.ID && after.Dialogs[0].BindingEpoch == d.BindingEpoch, after)
	checkControllerPending(p, after, run)
	stored := p.awaitOp("later", "cancelled")
	require.That(p.t, stored == cancelled, stored, cancelled)

	yes := true
	answer := proto.DialogResponse{Session: p.h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Confirmed: &yes}
	err = p.call(proto.MethodSessionDialog, answer, nil)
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

	settled := p.check("queues settled", p.controlSettled(1, 2)).Meta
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
			require.That(p.t, c["id"] == "queue-approval" && c["confirmed"] == true, c)
			calls = append(calls, "confirmed")
		}
	}
	want := []string{"/controller-hold", "confirmed"}
	require.That(p.t, slices.Equal(calls, want), calls, want)
}

func (p *piScenarioRun) abort() {
	p.hold()
	next, err := p.submit("later", "next", "waiting after abort")
	require.That(p.t, err == nil && next.OperationID == "later", err, next)
	checkControllerAck(p, next, "next", "queued")
	running := p.check("before abort", func(s proto.Snapshot) bool {
		return s.Meta.Busy && s.Meta.QueuedPreviews["later"].Text == "waiting after abort"
	})
	checkControllerPending(p, running.Meta, controllerReply[proto.OperationStatus](p, proto.MethodSessionSubmit), next)
	err = p.call(proto.MethodSessionAbort, proto.SessionRef{Session: p.h, Operation: "run", BindingEpoch: &running.Meta.BindingEpoch}, nil)
	require.That(p.t, err == nil && len(p.journal("abort")) == 1, err, p.journal("abort"))
	p.awaitOp("run", "failed")
	var later proto.OperationStatus
	err = p.call(proto.MethodOperationsGet, proto.OperationRef{OperationID: "later"}, &later)
	settled := p.check("abort settled", p.controlSettled(1, 1)).Meta
	_, prompts := p.piCalls(p.t)
	require.That(p.t, slices.Equal(prompts, []string{"/controller-hold"}), prompts)
	require.That(p.t, err == nil && later == next, err, later, next)
	checkControllerPending(p, settled, next)
	require.That(p.t, settled.QueuePaused && settled.QueuedPreviews["later"].Text == "waiting after abort",
		settled.QueuePaused, settled.QueuedPreviews)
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
	if !live.Meta.QueuePaused {
		p.t.Error("queue not paused on live failure before agent_end")
	}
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
