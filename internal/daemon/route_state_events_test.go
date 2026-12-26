//go:build linux

package daemon_test

import (
	"maps"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiControllerPendingDialogWire(t *testing.T) {
	p := piScenarioFixture(t, "BusyDialog", 1)
	p.hold()
	run := p.op("run")
	p.emit(`{"type":"extension_ui_request","id":"approval","method":"confirm","title":"Continue?"}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"pending"}}`)
	// A refused send must not disturb the live text or consume the dialog.
	pendingText := piScenarioText("pending")
	pending := p.check("dialog pending", pendingText).Meta
	require.That(t, pending.Busy && len(pending.Dialogs) == 1, pending)
	checkControllerPending(p, pending, run)
	in := localInput(pending, p.pi, "later", "adjust")
	requireSubmitBusy(p.observer, in)
	p.requirePiInputs(t, "/controller-hold")
	d := pending.Dialogs[0]
	require.That(t, d.Method == "confirm" && d.Title == "Continue?" && d.ID != "" &&
		d.ID != "approval" && d.BindingEpoch != 0 && d.BindingEpoch == pending.BindingEpoch, d)
	yes := true
	p.w.call(proto.MethodSessionDialog, proto.DialogResponse{Session: p.h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Confirmed: &yes}, nil)
	answered := p.check("approval answered", func(s proto.Snapshot) bool {
		return len(s.Meta.Dialogs) == 0 && pendingText(s)
	}).Meta
	require.That(t, answered.Busy && len(answered.Dialogs) == 0, answered)
	checkControllerPending(p, answered, run)

	delivered := p.local(in)
	require.That(t, delivered.State == "completed", delivered)
	after := p.check("adjusted", pendingText).Meta
	require.That(t, after.Busy && len(after.Dialogs) == 0, after)
	checkControllerPending(p, after, run)
	p.emit(`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"settled"}]}}`, `{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")
	answers := p.journal("extension_ui_response")
	want := map[string]any{"type": "extension_ui_response", "id": "approval", "confirmed": true}
	require.That(t, len(answers) == 1 && maps.Equal(answers[0], want), answers)
	p.requirePiDelivery(t, []string{"/controller-hold", in.Text}, 1)
	require.That(t, p.op("later") == delivered, "settlement changed delivery receipt")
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
	p.emit(`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"settled"}]}}`, `{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")
}
