//go:build linux

package daemon_test

import (
	"maps"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiControllerNativeQueueWire(t *testing.T) {
	p := piScenarioFixture(t, "Queues", 1)
	p.hold()
	// Native snapshots are display data, not requests to enqueue or dequeue.
	// Fence each update with unpersisted text; check also replays observer patches.
	p.emit(`{"type":"queue_update","steering":["interrupt"],"followUp":["later"]}`,
		`{"type":"extension_ui_request","id":"queue-approval","method":"confirm","title":"Continue native followup?"}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"pending"}}`)
	checkQueue := func(m proto.SessionMeta) {
		t.Helper()
		if !slices.Equal(m.Steering, []string{"interrupt"}) || !slices.Equal(m.FollowUp, []string{"later"}) {
			t.Errorf("native steering = %q, followUp = %q; want [interrupt], [later]", m.Steering, m.FollowUp)
		}
		require.That(t, slices.Contains(m.Intents, "followUp") && m.Actions.Dequeue && len(m.QueuedPreviews) == 0, m.Intents, m.QueuedPreviews)
	}
	pending := p.check("native queues", piScenarioText("pending")).Meta
	checkQueue(pending)
	require.That(t, len(pending.Dialogs) == 1, pending.Dialogs)
	d := pending.Dialogs[0]
	require.That(t, d.Method == "confirm" && d.Title == "Continue native followup?" && d.ID != "" &&
		d.ID != "queue-approval" && d.BindingEpoch != 0 && d.BindingEpoch == pending.BindingEpoch, d)
	yes := true
	p.w.call(proto.MethodSessionDialog, proto.DialogResponse{Session: p.h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Confirmed: &yes}, nil)
	answered := p.check("approval answered", piScenarioText("pending")).Meta
	require.That(t, len(answered.Dialogs) == 0, answered.Dialogs)
	checkQueue(answered)

	p.emit(`{"type":"queue_update","steering":[],"followUp":[]}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":" cleared"}}`)
	cleared := p.check("native queues cleared", piScenarioText("pending cleared")).Meta
	if cleared.Actions.Dequeue || len(cleared.Steering) != 0 || len(cleared.FollowUp) != 0 {
		t.Errorf("after empty snapshot: steering = %q, followUp = %q", cleared.Steering, cleared.FollowUp)
	}

	p.emit(`{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")
	answers := p.journal("extension_ui_response")
	want := map[string]any{"type": "extension_ui_response", "id": "queue-approval", "confirmed": true}
	require.That(t, len(answers) == 1 && maps.Equal(answers[0], want), answers)
	_, prompts := p.piCalls(t)
	require.That(t, slices.Equal(prompts, []string{"/controller-hold"}), prompts)
	for _, kind := range []string{"clear_queue", "abort"} {
		require.That(t, len(p.journal(kind)) == 0, kind)
	}
}

func TestPiControllerLiveStateWire(t *testing.T) {
	p := piScenarioFixture(t, "Compact", 1)
	p.hold()
	err := p.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: p.view.Meta.LogicalID, Name: "Local alias"}, nil)
	require.That(t, err == nil, err)
	p.check("alias during run", func(s proto.Snapshot) bool { return s.Meta.Name == "Local alias" })
	p.emit(`{"type":"session_info_changed","name":"Live title"}`,
		`{"type":"thinking_level_changed","level":"high"}`,
		`{"type":"compaction_start"}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"working"}}`)
	start := p.check("live state", piScenarioText("working")).Meta

	p.emit(`{"type":"session_info_changed","name":""}`,
		`{"type":"thinking_level_changed","level":"low"}`,
		`{"type":"compaction_end"}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":" done"}}`)
	end := p.check("live state cleared", piScenarioText("working done")).Meta
	if start.Name != "Live title" || end.Name != "" {
		t.Errorf("name: got %q -> %q, want Live title -> empty", start.Name, end.Name)
	}
	if start.Thinking != "high" || end.Thinking != "low" {
		t.Errorf("thinking: got %q -> %q, want high -> low", start.Thinking, end.Thinking)
	}
	if !start.Compacting || end.Compacting {
		t.Errorf("compacting: got %t -> %t, want true -> false", start.Compacting, end.Compacting)
	}
	p.emit(`{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")
}
