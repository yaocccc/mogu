package daemon_test

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiDialogDisplayWire(t *testing.T) {
	p := parityFixture(t, "Dialogs", 1)
	p.hold()
	p.emit(`{"type":"extension_ui_request","id":"native","method":"confirm","title":"Continue?","message":"Approve this step","token":"private"}`)
	d := p.check("pending", func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta.Dialogs[0]
	var display map[string]string
	require.NoError(t, json.Unmarshal(d.Raw, &display))
	require.That(t, len(display) == 5 && display["type"] == "extension_ui_request" && display["id"] == "native" &&
		display["method"] == "confirm" && display["title"] == "Continue?" && display["message"] == "Approve this step", display)
	require.That(t, d.ID != "" && d.ID != display["id"] && d.BindingEpoch != 0, d.ID, d.BindingEpoch)

	// The original id is display data, not a capability to answer.
	no := false
	answer := proto.DialogResponse{Session: p.h, Dialog: display["id"], BindingEpoch: &d.BindingEpoch, Confirmed: &no}
	p.w.fails(proto.CodeNotFound, proto.MethodSessionDialog, answer)
	answer.Dialog = d.ID
	p.w.call(proto.MethodSessionDialog, answer, nil)
	p.w.fails(proto.CodeNotFound, proto.MethodSessionDialog, answer)
	p.emit(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Done"}]}}`, `{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")
	answers := p.journal("extension_ui_response")
	require.That(t, len(answers) == 1 && answers[0]["id"] == "native" && answers[0]["confirmed"] == false, answers)
}
