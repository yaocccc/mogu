//go:build linux

package daemon_test

import (
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestControllerPiLiveTurnAfterBindingError(t *testing.T) {
	e, m := controllerPi(t)
	observer := recoveryPeer(t, e.fixture)
	s := observer.snapshot(m.Session)
	// This subscription must carry both turns, including the transition from
	// the live tail to native history. Never repair the view by resubscribing.
	advance := func(ready func() bool) {
		t.Helper()
		for !ready() {
			p := readWireEvent[proto.Patch](observer, proto.EventSessionPatch)
			if p.Session == m.Session {
				require.NoError(t, s.Apply(p))
			}
		}
	}

	var ref proto.SessionInfo
	var epoch uint64
	checkWriter := func() {
		t.Helper()
		require.That(t, epoch != 0 && s.Meta.BindingEpoch == epoch && s.Meta.Phase == proto.PhaseLive &&
			m.LogicalID != "" && s.Meta.LogicalID == m.LogicalID && s.Meta.Source == "secondary" && s.Meta.NativeID == "seed",
			"lost bound identity", epoch, s.Meta.BindingEpoch)
	}
	turn := func(id, input, userID string, n int) {
		t.Helper()
		e.submit(m.Session, e.pi, id, input, "accepted")
		if epoch == 0 {
			ref = e.piControlRef(t)
		}

		// Only message_end writes the assistant entry. A later name proves
		// delivery of the delta without depending on its display to proceed.
		partial, final := id+" partial", id+" final"
		e.control(t, ref,
			`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"`+partial+`"}}`,
			`{"type":"fixture_marker","name":"`+id+` streaming"}`)
		advance(func() bool { return s.Meta.NativeName == id+" streaming" })
		if epoch == 0 {
			epoch = s.Meta.BindingEpoch
		}
		checkWriter()
		require.That(t, e.op(id).State == "accepted", id, "settled before message_end")
		if !s.Meta.Busy || !s.Meta.Working.Active || len(s.Items) != n ||
			s.Items[n-1].Role != "assistant" || !s.Items[n-1].Running || s.Items[n-1].Text != partial {
			t.Errorf("%s accepted: missing live %q before message_end (epoch=%d busy=%t working=%t rows=%d)",
				id, partial, epoch, s.Meta.Busy, s.Meta.Working.Active, len(s.Items))
		}

		e.control(t, ref,
			`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"`+final+`"}]}}`,
			`{"type":"agent_settled"}`)
		e.await(t, id, "completed")
		// Idle can precede readback. Wait for the persisted user cursor.
		advance(func() bool { return !s.Meta.Busy && len(s.Items) >= n && s.Items[n-2].ID == userID })
		checkWriter()
		u, a := s.Items[n-2], s.Items[n-1]
		require.That(t, len(s.Items) == n && u.Role == "user" && u.Text == input && a.Role == "assistant" &&
			a.Text == final && !a.Running && !s.Meta.Working.Active, id, "incorrect terminal stream")
		t.Logf("%s completed on epoch %d: %q", id, epoch, a.Text)
	}

	turn("first", "/controller-hold", "e1/0", 3) // seed, user, assistant
	require.That(t, len(s.Meta.PendingOperations) == 0, "first turn left a pending operation")
	// A binding error must withdraw the pending dialog. This distinguishes
	// error handling from merely ignoring the malformed event.
	e.control(t, ref, `{"type":"extension_ui_request","id":"pending","method":"confirm","title":"Approve?"}`)
	advance(func() bool { return len(s.Meta.Dialogs) == 1 })
	pending := s.Meta.Dialogs[0]
	requireSubmitBusy(e.w, localInput(s.Meta, e.pi, "during-dialog", "not an answer"))
	// The valid name is a FIFO barrier: the malformed event must land after
	// settlement and before even submitting the next prompt.
	e.control(t, ref, `{"type":"session_info_changed","name":42}`,
		`{"type":"fixture_marker","name":"after malformed event"}`)
	advance(func() bool { return s.Meta.NativeName == "after malformed event" })
	checkWriter()
	require.That(t, !s.Meta.Busy && len(s.Meta.Dialogs) == 0 && len(s.Meta.PendingOperations) == 0 && e.op("first").State == "completed", s.Meta)
	e.w.fails(proto.CodeNotFound, proto.MethodSessionDialog, proto.DialogResponse{
		Session: m.Session, Dialog: pending.ID, BindingEpoch: &epoch, Confirmed: new(true),
	})
	// Revoking the UI grant doesn't settle the native dialog. The writer
	// must refuse a fresh prompt until native settlement arrives.
	e.submit(m.Session, e.pi, "withdrawn", "not an answer", "failed")
	require.That(t, e.op("withdrawn").Reason == "writer_busy")
	e.control(t, ref, `{"type":"agent_settled"}`, `{"type":"fixture_marker","name":"dialog settled"}`)
	advance(func() bool { return s.Meta.NativeName == "dialog settled" })
	turn("second", "/fixture-hold", "e3/0", 5)
	e.requirePiInputs(t, "/controller-hold", "/fixture-hold")
	require.That(t, starts(t, e.root) == 1 && e.piControlRef(t).NativeID == ref.NativeID, "Pi restarted")
}
