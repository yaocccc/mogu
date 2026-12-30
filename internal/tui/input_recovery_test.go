package tui

import (
	"slices"

	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestDetachRestoresOnlyNewestInput(t *testing.T) {
	for _, stage := range []string{"submitting", "admitted", "session-closed", "setup"} {
		t.Run(stage, func(t *testing.T) {
			m, d, x := boundWithModels(t)
			d.on(proto.MethodSessionSubmit, replyToSubmit("send_attempting", "", false))
			x.setDraft("older")
			drain(t, m, m.send())
			first := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
			const want = "newer [image1]"
			x.setDraft(want)
			x.images, x.handoffDraft = []view.Image{imgB}, true
			var second string
			if stage == "setup" {
				x.echoes = []*echo{{draft: want, images: x.images, handoff: true}}
				x.sending = true
				x.setDraft("")
				x.clearImages()
			} else {
				cmd := m.send()
				second = x.sendingOp
				require.That(t, cmd != nil && second != "" && second != first.OperationID)
				if stage == "admitted" {
					drain(t, m, cmd)
					require.That(t, nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit).OperationID == second)
				}
				x.echoes = nil // native rows can retire optimistic echoes
			}
			if stage == "session-closed" {
				m.closedByDaemon(x)
			} else {
				m.dropConnection()
			}
			require.That(t, x.editor.Value() == want && slices.Equal(x.images, []view.Image{imgB}) && x.handoffDraft, "older send stole editor", x.editor.Value())
			require.That(t, x.uncertain[first.OperationID].draft == "older" && len(x.unsent) == 0 && !x.sending)
			if second != "" {
				require.That(t, x.uncertain[second].draft == want && x.uncertain[second].handoff)
				x.images[0] = imgA
				require.That(t, x.uncertain[second].images[0] == imgB, "receipt copy aliases editor")
			}
			x.setDraft("edited")
			m.operationUpdate(x, proto.OperationStatus{LogicalID: "L", OperationID: first.OperationID, State: "unknown"})
			require.That(t, x.editor.Value() == "edited", "delayed uncertainty overwrote recovered input")
			m.operationUpdate(x, proto.OperationStatus{LogicalID: "L", OperationID: first.OperationID, State: "failed", NotDelivered: true})
			require.That(t, x.editor.Value() == "older", "lost authoritative refusal")
			noQueuedRequest(t, d)
		})
	}
}

func TestSubmitUncertainInputNeverJoinsNextFrame(t *testing.T) {
	for _, tc := range []struct{ state, reason string }{
		{"unknown", "writer_unavailable"}, {"error", "reconciliation_required"}, {"failed", "unrecognized_failure"},
		{"error", "not_accepted"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			m, d, x := boundWithModels(t)
			d.on(proto.MethodSessionSubmit, replyToSubmit(tc.state, tc.reason, false))
			if tc.state == "error" {
				d.on(proto.MethodSessionSubmit, func(proto.Frame) (any, *proto.Error) {
					return nil, &proto.Error{Code: proto.CodeUnknown, Reason: tc.reason}
				})
			}
			x.editor.SetValue("  A [image1]  ")
			x.images = []view.Image{imgA}
			cmd := m.send()
			x.editor.SetValue("B [image1]")
			x.images = []view.Image{imgB}
			drain(t, m, cmd)
			var a proto.SubmitParams
			viewRequest(t, d, proto.MethodSessionSubmit, &a)
			require.That(t, m.canReviewReceipts(x) == (tc.state != "failed"), "unexpected receipt actions", m.toast)
			if tc.state == "failed" {
				require.That(t, x.editor.Value() == "B [image1]" && slices.Equal(x.images, []view.Image{imgB}), "turn failure overwrote fresh input")
			} else {
				require.That(t, x.editor.Value() == "  A [image1]  " && slices.Equal(x.images, []view.Image{imgA}), "original draft or image lost")
				x.setDraft("B [image1]")
				x.images = []view.Image{imgB}
			}
			d.on(proto.MethodSessionSubmit, replyToSubmit("completed", "", false))
			drain(t, m, m.send())
			b := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
			require.That(t, b.Text == "B [image1]" && b.OperationID != a.OperationID && slices.Equal(b.Images, []view.Image{imgB}), b)
			noQueuedRequest(t, d)
		})
	}
}

func TestUnknownDeliveryOnlyProvenUnsentRestoresAgain(t *testing.T) {
	for _, tc := range []struct {
		state, reason string
		notDelivered  bool
		want          string
	}{
		{"failed", "not_accepted", true, "A"},
		{"failed", "writer_unavailable", true, "A"},
		{"failed", proto.HandoffRequired, true, "A"},
		{"failed", "new_refusal", true, "A"},
		{"failed", "writer_busy", false, "B"},
		{"interrupted_unsent", "no_proof", false, "B"},
		{"failed", "turn_failed", false, "B"},
		{"failed", "interrupted", false, "B"},
		{"accepted", "terminal_unknown", false, "B"},
		{"acknowledged", "", false, "B"},
		{"acknowledged", "conflicting_ack", true, "B"},
		{"completed", "conflicting_completion", true, "B"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			m, d, x := boundWithModels(t)
			d.on(proto.MethodSessionSubmit, replyToSubmit("unknown", "", false))
			x.editor.SetValue("A")
			drain(t, m, m.send())
			require.That(t, x.editor.Value() == "A", x.editor.Value())
			x.editor.SetValue("B")
			var p proto.SubmitParams
			viewRequest(t, d, proto.MethodSessionSubmit, &p)
			status := proto.OperationStatus{OperationID: p.OperationID, LogicalID: x.logicalID, State: tc.state, Reason: tc.reason, NotDelivered: tc.notDelivered}
			for range 2 {
				drain(t, m, event(m, proto.EventSessionOperationChanged, status))
			}
			if x.editor.Value() != tc.want || len(x.uncertain) != 0 {
				t.Fatal("late or duplicate receipt mishandled", x.editor.Value())
			}
			noQueuedRequest(t, d)
		})
	}
}

func TestRejectedBeforeSubmitReplyReleasesComposer(t *testing.T) {
	m, d, x := boundWithModels(t)
	d.on(proto.MethodSessionSubmit, replyToSubmit("send_attempting", "", false))
	x.setDraft("first")
	m.send()()
	p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
	x.setDraft("fresh")
	failed := proto.OperationStatus{LogicalID: x.logicalID, OperationID: p.OperationID, State: "failed", NotDelivered: true, Reason: "not_accepted", Seq: 2}
	drain(t, m, event(m, proto.EventSessionOperationChanged, failed))
	require.That(t, x.editor.Value() == "first" && len(x.echoes) == 0 && !x.sending, "rejection left a pending echo or locked the composer")
	x.setDraft("after rejection")
	select {
	case reply := <-m.conn.Events():
		drain(t, m, m.receive(reply))
	case <-time.After(2 * time.Second):
		t.Fatal("missing submit reply")
	}
	require.That(t, x.editor.Value() == "after rejection" && len(x.operations) == 0 && !m.canReviewReceipts(x), "late reply revived rejected submission")
	noQueuedRequest(t, d)
}

func TestAsyncNotAcceptedOverwritesOnlyOrigin(t *testing.T) {
	m, d, x := boundWithModels(t)
	d.on(proto.MethodSessionSubmit, replyToSubmit("send_attempting", "", false))
	const draft = "  original [image2]  "
	x.editor.SetValue(draft)
	x.images = []view.Image{imgA, imgB}
	cmd := m.send()
	require.That(t, x.editor.Value() == "" && len(x.images) == 0, "input did not clear immediately")
	drain(t, m, cmd)
	p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
	require.That(t, p.Text == "original [image1]" && slices.Equal(p.Images, []view.Image{imgB}), p)
	x.setDraft("intervening text [image1]")
	x.images = []view.Image{imgB}
	other := m.addTab(x.cwd)
	other.explicit = true
	other.setDraft("other tab")
	drain(t, m, m.activate(other))
	status := proto.OperationStatus{LogicalID: x.logicalID, OperationID: p.OperationID, State: "failed", NotDelivered: true, Reason: "not_accepted", Seq: 2}
	drain(t, m, event(m, proto.EventSessionOperationChanged, status))
	require.That(t, m.cur == other && other.editor.Value() == "other tab", "rejection changed the focused tab")
	require.That(t, x.editor.Value() == draft && slices.Equal(x.images, []view.Image{imgA, imgB}), x.editor.Value(), x.images)
	require.That(t, len(x.unsent)+len(x.uncertain)+len(x.operations) == 0 && !m.canReviewReceipts(x), "rejection retained a saved copy")
	x.setDraft("newer")
	drain(t, m, event(m, proto.EventSessionOperationChanged, status))
	require.That(t, x.editor.Value() == "newer", "duplicate receipt restored twice")
	noQueuedRequest(t, d)
}

func TestCheckpointAndTransferRefusalsRestoreAttachments(t *testing.T) {
	for _, reason := range []string{"new_refusal", "history_checkpoint_unverified", proto.HandoffRequired, "route_unavailable", "unsupported_images", "unsupported_thinking", "writer_busy"} {
		t.Run(reason, func(t *testing.T) {
			m, d, x := boundWithModels(t)
			if reason == "history_checkpoint_unverified" || reason == "new_refusal" {
				d.on(proto.MethodSessionSubmit, func(proto.Frame) (any, *proto.Error) {
					return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: reason, NotDelivered: true}
				})
			} else {
				d.on(proto.MethodSessionSubmit, replyToSubmit("failed", reason, true))
			}
			x.editor.SetValue("A [image1]")
			x.images = []view.Image{imgA}
			cmd := m.send()
			x.editor.SetValue("B [image1]")
			x.images = []view.Image{imgB}
			drain(t, m, cmd)
			viewRequest(t, d, proto.MethodSessionSubmit, nil)
			if reason == "new_refusal" {
				mustContain(t, m, "草稿已恢复", reason)
			}
			if x.editor.Value() != "A [image1]" || !slices.Equal(x.images, []view.Image{imgA}) || len(x.operations)+len(x.uncertain)+len(x.unsent) != 0 {
				t.Fatal("refusal lost a draft or left a phantom operation", x.editor.Value())
			}
		})
	}
}

func TestDeleteDuringSubmitKeepsDeliveryWarning(t *testing.T) {
	m, d, x := boundWithModels(t)
	x.setDraft("original")
	m.send()()
	nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
	_ = event(m, proto.EventSessionClosed, proto.SessionClosed{Session: x.session, Reason: "deleted"})
	require.That(t, x.editor.Value() == "original" && x.session == "", x.editor.Value())
	mustContain(t, m, "送达情况未知", "草稿已恢复")
	noRequest(t, d)
}

func TestCloseEventDuringSubmitRestoresDraft(t *testing.T) {
	m, d, x := boundWithModels(t)
	x.editor.SetValue("A")
	cmd := m.send()
	cmd() // receipt not yet consumed
	var p proto.SubmitParams
	viewRequest(t, d, proto.MethodSessionSubmit, &p)
	x.editor.SetValue("B")
	_ = event(m, proto.EventSessionClosed, proto.SessionClosed{Session: x.session, Reason: "stopped"})
	require.That(t, x.editor.Value() == "A" && x.uncertain[p.OperationID].draft == "A" && !x.sending, "lost handle did not restore the draft")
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
	openDelete(t, m, d, target{logicalID: x.logicalID, nativeDelete: true})
	press(t, m, key('y'))
	var p proto.SessionsDeleteParams
	viewRequest(t, d, proto.MethodSessionsDelete, &p)
	require.That(t, p.LogicalID == ref.LogicalID && p.File == "" && !p.Force && m.top() == nil, "busy logical delete offered force", p)
}
