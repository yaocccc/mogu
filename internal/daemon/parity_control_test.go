//go:build linux

package daemon_test

import (
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func (p *parityRun) controlSettled(user, messages int, liveID string) func(proto.Snapshot) bool {
	return func(s proto.Snapshot) bool {
		return len(s.Items) >= messages && p.historyReady(s, user, messages, liveID)
	}
}

func (p *parityRun) queues() {
	p.hold()
	steer, err := p.submit("steer", "steer", "native interruption")
	require.That(p.t, err == nil && steer.State == "accepted", err, steer)
	followUp, followErr := p.submit("followUp", "followUp", "native follow-up")
	p.submit("later", "next", "daemon next")

	// The fixture emits queue_update and any approval before the prompt ACK.
	// Fence those frames with visible output, not the presence of either queue.
	p.emit(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Checking queues"}}`)
	queued := p.check("queues submitted", func(s proto.Snapshot) bool {
		return len(s.Items) > 0 && s.Items[len(s.Items)-1].Text == "Checking queues"
	})
	if !slices.Equal(queued.Meta.Steering, []string{"native interruption"}) {
		p.t.Errorf("before dequeue: steering = %q, want [native interruption]", queued.Meta.Steering)
	}
	p.call(proto.MethodSessionDequeue, proto.SessionRef{Session: p.h}, nil)
	p.emit(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Queues checked"}]}}`)
	p.check("native dequeue", func(s proto.Snapshot) bool {
		return len(s.Items) > 0 && s.Items[len(s.Items)-1].Text == "Queues checked"
	})
	p.call(proto.MethodSessionCancelPending, proto.OperationRef{Session: p.h, OperationID: "later"}, nil)
	p.awaitOp("later", "cancelled")

	// A native follow-up opens a confirmation. Use its displayed handle when
	// available, but issue the same answer even if admission was refused.
	d := proto.Dialog{ID: "queue-approval", BindingEpoch: queued.Meta.BindingEpoch}
	if len(queued.Meta.Dialogs) == 1 {
		d = queued.Meta.Dialogs[0]
	}
	yes := true
	p.call(proto.MethodSessionDialog, proto.DialogResponse{Session: p.h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Confirmed: &yes}, nil)
	p.emit(`{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")

	// The run and its inputs settle in separate writes. Probe admitted inputs
	// without recording intermediate replies or prescribing the outcome.
	waitTerminal := func(id string) {
		waitFor(p.t, 5*time.Second, id+" terminal", func() bool {
			op := callResult[proto.OperationStatus](p.w, proto.MethodOperationsGet, proto.OperationRef{OperationID: id})
			if op.State == "completed" || op.State == "failed" {
				return true
			}
			require.That(p.t, op.State == "accepted" && op.Reason == "", id, op)
			return false
		})
	}
	waitTerminal("steer")
	if followErr == nil && followUp.State == "accepted" {
		waitTerminal("followUp")
	}

	// A withdrawn input, an input settled with the run and an unregistered
	// operation have different public outcomes. Query all of them unconditionally.
	for _, id := range []string{"steer", "followUp"} {
		p.call(proto.MethodOperationsGet, proto.OperationRef{OperationID: id}, nil)
	}
	p.check("queues settled", p.controlSettled(1, 2, "live-1/0"))
}

func (p *parityRun) abort() {
	p.hold()
	next, err := p.submit("later", "next", "waiting after abort")
	require.That(p.t, err == nil && next.State == "queued", err, next)
	running := p.check("before abort", func(s proto.Snapshot) bool {
		return s.Meta.Busy && s.Meta.QueuedPreviews["later"].Text == "waiting after abort"
	})
	p.call(proto.MethodSessionAbort, proto.SessionRef{Session: p.h, Operation: "run", BindingEpoch: &running.Meta.BindingEpoch}, nil)
	p.awaitOp("run", "failed")
	var later proto.OperationStatus
	err = p.call(proto.MethodOperationsGet, proto.OperationRef{OperationID: "later"}, &later)
	settled := p.check("abort settled", p.controlSettled(1, 1, "live-1/0")).Meta
	_, prompts := p.piCalls(p.t)
	require.That(p.t, slices.Equal(prompts, []string{"/controller-hold"}), prompts)
	require.That(p.t, err == nil && later.OperationID == "later" && later.State == "queued", err, later)
	pending := settled.PendingOperations
	require.That(p.t, settled.QueuePaused && settled.QueuedPreviews["later"].Text == "waiting after abort" &&
		len(pending) == 1 && pending[0].OperationID == "later" && pending[0].Intent == "next" && pending[0].State == "queued",
		settled.QueuePaused, settled.QueuedPreviews, pending)
}

func (p *parityRun) failure() {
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
	// Only the direct path displays the native diagnostic before readback.
	if p.owner.ID != p.cfg.BackendConfigs[0].ID &&
		(strings.Contains(stringify(live), "fixture failure") || strings.Contains(stringify(p.changes), "fixture failure")) {
		p.t.Error("controller exposed the native diagnostic before settlement")
	}
	p.emit(`{"type":"agent_end"}`, `{"type":"agent_settled"}`)
	p.awaitOp("run", "failed")
	p.check("failure settled", p.controlSettled(1, 2, "live-1/0"))
}

func (p *parityRun) dialogs() {
	p.hold()
	p.emit(`{"type":"extension_ui_request","id":"approval","method":"confirm","title":"Continue?","message":"Approve this step"}`)
	approval := p.check("approval pending", func(s proto.Snapshot) bool {
		return len(s.Meta.Dialogs) == 1 && s.Meta.Dialogs[0].Method == "confirm"
	}).Meta.Dialogs[0]
	yes := true
	err := p.call(proto.MethodSessionDialog, proto.DialogResponse{Session: p.h, Dialog: approval.ID, BindingEpoch: &approval.BindingEpoch, Confirmed: &yes}, nil)
	require.That(p.t, err == nil, err)

	p.emit(`{"type":"extension_ui_request","id":"name","method":"input","title":"Your name?","placeholder":"type here"}`)
	input := p.check("input pending", func(s proto.Snapshot) bool {
		return len(s.Meta.Dialogs) == 1 && s.Meta.Dialogs[0].Method == "input"
	}).Meta.Dialogs[0]
	name := "Ada"
	err = p.call(proto.MethodSessionDialog, proto.DialogResponse{Session: p.h, Dialog: input.ID, BindingEpoch: &input.BindingEpoch, Value: &name}, nil)
	require.That(p.t, err == nil, err)
	p.emit(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Dialogs complete"}]}}`, `{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")
	p.check("dialogs settled", p.controlSettled(1, 2, "live-1/0"))
	answers := p.journal("extension_ui_response")
	require.That(p.t, len(answers) == 2 && answers[0]["id"] == "approval" && answers[0]["confirmed"] == true &&
		answers[1]["id"] == "name" && answers[1]["value"] == "Ada", answers)
}
