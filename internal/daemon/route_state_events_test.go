//go:build linux

package daemon_test

import (
	"maps"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiControllerPendingDialogWire(t *testing.T) {
	t.Parallel()
	p := piScenarioFixture(t, "Queues", 1)
	p.hold()
	op := p.submitNext(p.h, "later", "later")
	require.That(t, op.State == "queued", op)
	p.emit(`{"type":"extension_ui_request","id":"queue-approval","method":"confirm","title":"Continue?"}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"pending"}}`)
	// Answering the dialog must not consume a pending next. Check the
	// observer's patch replay as well as the submitting peer's snapshots.
	pendingText := piScenarioText("pending")
	checkQueue := func(label string) proto.SessionMeta {
		t.Helper()
		m := p.check(label, func(s proto.Snapshot) bool {
			return pendingText(s) && len(s.Meta.Intents) != 0
		}).Meta
		require.That(t, slices.Equal(m.Intents, []string{"next"}) && len(m.QueuedPreviews) == 1 && m.QueuedPreviews["later"].Text == "later", m)
		return m
	}
	pending := checkQueue("dialog pending")
	require.That(t, len(pending.Dialogs) == 1, pending.Dialogs)
	d := pending.Dialogs[0]
	require.That(t, d.Method == "confirm" && d.Title == "Continue?" && d.ID != "" &&
		d.ID != "queue-approval" && d.BindingEpoch != 0 && d.BindingEpoch == pending.BindingEpoch, d)
	yes := true
	p.w.call(proto.MethodSessionDialog, proto.DialogResponse{Session: p.h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Confirmed: &yes}, nil)
	answered := checkQueue("approval answered")
	require.That(t, len(answered.Dialogs) == 0, answered.Dialogs)

	p.w.call(proto.MethodSessionCancelPending, proto.OperationRef{Session: p.h, OperationID: "later"}, nil)
	p.awaitOp("later", "cancelled")
	cleared := p.check("cancelled", pendingText).Meta
	require.That(t, len(cleared.QueuedPreviews) == 0 && cleared.Busy, cleared)

	p.emit(`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"settled"}]}}`, `{"type":"agent_settled"}`)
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
	t.Parallel()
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
	p.emit(`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"settled"}]}}`, `{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")
}
