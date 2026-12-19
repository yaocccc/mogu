//go:build linux

package daemon_test

import (
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// The operation can settle before history readback replaces the streaming row.
func controlSettled(messages int) func(proto.Snapshot) bool {
	return func(s proto.Snapshot) bool {
		return !s.Meta.Busy && len(s.Items) >= messages && s.Items[len(s.Items)-1].MessageIndex > 0
	}
}

func (p *parityRun) queues() {
	p.hold()
	p.submit("steer", "steer", "native interruption")
	p.submit("followUp", "followUp", "native follow-up")
	p.submit("later", "next", "daemon next")

	// The fixture emits queue_update and any approval before the prompt ACK.
	// Fence those frames with visible output, not the presence of either queue.
	p.emit(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Checking queues"}}`)
	queued := p.check("queues submitted", func(s proto.Snapshot) bool {
		return len(s.Items) > 0 && s.Items[len(s.Items)-1].Text == "Checking queues"
	})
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
	// A withdrawn input, an input settled with the run and an unregistered
	// operation have different public outcomes. Query all of them unconditionally.
	for _, id := range []string{"steer", "followUp"} {
		p.call(proto.MethodOperationsGet, proto.OperationRef{OperationID: id}, nil)
	}
	p.check("queues settled", controlSettled(2))
}

func (p *parityRun) abort() {
	p.hold()
	p.submit("later", "next", "waiting after abort")
	running := p.check("before abort", func(s proto.Snapshot) bool {
		return s.Meta.Busy && s.Meta.QueuedPreviews["later"].Text == "waiting after abort"
	})
	p.call(proto.MethodSessionAbort, proto.SessionRef{Session: p.h, Operation: "run", BindingEpoch: &running.Meta.BindingEpoch}, nil)
	p.awaitOp("run", "failed")
	p.call(proto.MethodOperationsGet, proto.OperationRef{OperationID: "later"}, nil)
	p.check("abort settled", controlSettled(1))
}

func (p *parityRun) failure() {
	p.hold()
	p.emit(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Partial reply"}],"stopReason":"error","errorMessage":"fixture failure"}}`)
	// Hold the terminal edge until the live error is visible. History readback
	// can replace it with the persisted message, including its diagnostic.
	p.check("failure reported", func(s proto.Snapshot) bool {
		for _, item := range s.Items {
			if item.Text == "Partial reply" {
				return true
			}
		}
		return false
	})
	p.emit(`{"type":"agent_end"}`, `{"type":"agent_settled"}`)
	p.awaitOp("run", "failed")
	p.check("failure settled", controlSettled(2))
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
	p.check("dialogs settled", controlSettled(2))
	answers := p.journal("extension_ui_response")
	require.That(p.t, len(answers) == 2 && answers[0]["id"] == "approval" && answers[0]["confirmed"] == true &&
		answers[1]["id"] == "name" && answers[1]["value"] == "Ada", answers)
}
