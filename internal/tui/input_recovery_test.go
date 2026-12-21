package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func choosePending(t *testing.T, m *Model, action string) {
	t.Helper()
	press(t, m, key('r', tea.ModAlt))
	p := m.top()
	require.That(t, p != nil && p.kind == kindList, "missing pending actions")
	p.selectValue(action)
	require.Thatf(t, p.options[p.selected].value == action, "no %s in pending actions", action)
	press(t, m, key(tea.KeyEnter))
}

func TestSubmitUncertainInputNeverJoinsNextFrame(t *testing.T) {
	for _, tc := range []struct{ state, reason string }{
		{"unknown", "target_receipt_missing"}, {"error", "reconciliation_required"}, {"failed", "unrecognized_failure"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			m, d, x := boundFixture(t)
			m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
			d.on(proto.MethodSessionSubmit, replyToSubmit(tc.state, tc.reason))
			if tc.state == "error" {
				d.on(proto.MethodSessionSubmit, func(proto.Frame) (any, *proto.Error) {
					return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: tc.reason}
				})
			}
			x.editor.SetValue("  A [image1]  ")
			x.images = []view.Image{imgA}
			cmd := m.send(false)
			x.editor.SetValue("B [image1]")
			x.images = []view.Image{imgB}
			drain(t, m, cmd)
			var a, b proto.SubmitParams
			viewRequest(t, d, proto.MethodSessionSubmit, &a)
			require.That(t, x.editor.Value() == "B [image1]" && slices.Equal(x.images, []view.Image{imgB}) && strings.Contains(m.toast.text, "alt+r"), "unknown delivery changed the editor or lacked a recovery hint", m.toast)
			choosePending(t, m, "retrieve")
			require.That(t, x.editor.Value() == "B [image1]" && slices.Equal(x.images, []view.Image{imgB}) && len(x.uncertain) == 1, "recovery overwrote the current draft or lost the held input")
			d.on(proto.MethodSessionSubmit, replyToSubmit("accepted", ""))
			drain(t, m, m.send(false))
			viewRequest(t, d, proto.MethodSessionSubmit, &b)
			require.That(t, b.Text == "B [image1]" && slices.Equal(b.Images, []view.Image{imgB}) && b.OperationID != a.OperationID, "old input appeared in next request", b.Text)
			choosePending(t, m, "retrieve")
			require.That(t, x.editor.Value() == "  A [image1]  " && slices.Equal(x.images, a.Images) && len(x.uncertain) == 0, "explicit recovery lost the exact draft or attachment")
			noQueuedRequest(t, d)
		})
	}
}

func TestUnknownDeliveryOnlyProvenUnsentCanRestore(t *testing.T) {
	for _, tc := range []struct {
		state, reason string
		restore       bool
	}{
		{"failed", "writer_unavailable", true}, {"failed", "target_receipt_missing", true},
		{"failed", "turn_failed", false}, {"failed", "interrupted", false}, {"accepted", "terminal_unknown", false},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			m, d, x := boundFixture(t)
			d.on(proto.MethodSessionSubmit, replyToSubmit("unknown", ""))
			x.editor.SetValue("A")
			cmd := m.send(false)
			x.editor.SetValue("B")
			drain(t, m, cmd)
			var p proto.SubmitParams
			viewRequest(t, d, proto.MethodSessionSubmit, &p)
			status := proto.OperationStatus{OperationID: p.OperationID, LogicalID: x.logicalID, State: tc.state, Reason: tc.reason}
			for range 2 {
				drain(t, m, event(m, proto.EventSessionOperationChanged, status))
			}
			want := "B"
			if tc.restore {
				want = "A\n\nB"
			}
			if x.editor.Value() != want || len(x.uncertain) != 0 {
				t.Fatal("late or duplicate receipt mishandled", x.editor.Value())
			}
			noQueuedRequest(t, d)
		})
	}
}

func TestCheckpointAndTransferRefusalsRestoreAttachments(t *testing.T) {
	for _, reason := range []string{"history_checkpoint_unverified", "source_tail_unverified", "handoff_budget", "handoff_model_unconfirmed", "handoff_model_window_unconfirmed", "handoff_model_text_input_unconfirmed", "handoff_image_readback_unsupported"} {
		t.Run(reason, func(t *testing.T) {
			m, d, x := boundFixture(t)
			m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
			if reason == "history_checkpoint_unverified" {
				d.on(proto.MethodSessionSubmit, func(proto.Frame) (any, *proto.Error) {
					return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: reason}
				})
			} else {
				d.on(proto.MethodSessionSubmit, replyToSubmit("failed", reason))
			}
			x.editor.SetValue("A [image1]")
			x.images = []view.Image{imgA}
			cmd := m.send(false)
			x.editor.SetValue("B [image1]")
			x.images = []view.Image{imgB}
			drain(t, m, cmd)
			viewRequest(t, d, proto.MethodSessionSubmit, nil)
			if x.editor.Value() != "A [image1]\n\nB [image2]" || !slices.Equal(x.images, []view.Image{imgA, imgB}) || len(x.operations)+len(x.uncertain)+len(x.unsent) != 0 {
				t.Fatal("refusal lost a draft or left a phantom operation", x.editor.Value())
			}
		})
	}
}

func TestCloseEventDuringSubmitDoesNotRestoreEcho(t *testing.T) {
	m, d, x := boundFixture(t)
	x.editor.SetValue("A")
	cmd := m.send(false)
	cmd() // receipt not yet consumed
	var p proto.SubmitParams
	viewRequest(t, d, proto.MethodSessionSubmit, &p)
	x.editor.SetValue("B")
	_ = event(m, proto.EventSessionClosed, proto.SessionClosed{Session: x.session, Reason: "stopped"})
	require.That(t, x.editor.Value() == "B" && x.uncertain[p.OperationID].draft == "A" && !x.sending, "lost handle mixed the in-flight echo into the draft")
	noRequest(t, d)
}

func TestHideDirtyAndBusyFilelessDelete(t *testing.T) {
	m, d, x := boundFixture(t)
	x.editor.SetValue("unsent [image1]")
	x.images = []view.Image{imgA}
	m.askDelete(target{logicalID: x.logicalID})
	press(t, m, key('y'))
	hide := req(t, d)
	require.That(t, hide.Method == proto.MethodSessionsHide, hide.Method)
	ref, err := decode[proto.LogicalRef](hide.Params)
	require.NoError(t, err)
	viewRequest(t, d, proto.MethodSessionsList, nil)
	require.That(t, ref.LogicalID == x.logicalID && m.hidden[x.logicalID] && m.top() != nil, "hide did not protect the dirty tab")
	press(t, m, key('n'))
	require.That(t, m.byLogical(ref.LogicalID) == x && x.editor.Value() == "unsent [image1]" && slices.Equal(x.images, []view.Image{imgA}), "hide lost the draft")
	d.on(proto.MethodSessionsDelete, func(proto.Frame) (any, *proto.Error) { return nil, &proto.Error{Code: proto.CodeBusy} })
	m.askDelete(target{logicalID: x.logicalID, nativeDelete: true})
	press(t, m, key('y'))
	var p proto.SessionsDeleteParams
	viewRequest(t, d, proto.MethodSessionsDelete, &p)
	require.That(t, p.LogicalID == ref.LogicalID && p.File == "" && !p.Force && m.top() == nil, "busy logical delete offered force", p)
}
