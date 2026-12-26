//go:build linux

package daemon_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

const invalidPiEvent = `{"type":"fixture_invalid_frame"}`
const afterInvalidPiEvent = `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"after invalid frame"}}`

func waitAfterInvalidFrame(t *testing.T, w *wire, h string) proto.SessionMeta {
	t.Helper()
	s := w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		require.That(t, s.Meta.Phase == proto.PhaseLive && s.Meta.SwitchState != "unknown" && s.Meta.SwitchState != "blocked" && len(s.Meta.Dialogs) == 0, s.Meta.Phase, s.Meta.Error)
		return len(s.Items) > 0 && s.Items[len(s.Items)-1].Text == "after invalid frame"
	})
	require.That(t, s.Meta.Busy, "malformed event settled the turn")
	return s.Meta
}

func TestPiInvalidFrameWire(t *testing.T) {
	f := setup(t, 0)
	w := f.connect(t)
	i := w.create()
	before := w.snapshot(i.Session).Meta
	f.control(t, i, `{"type":"agent_start"}`, invalidPiEvent, afterInvalidPiEvent)
	after := waitAfterInvalidFrame(t, w, i.Session)
	require.That(t, after.BindingEpoch == before.BindingEpoch, "writer replaced")
	warnings := 0
	for _, e := range w.events {
		data := string(e.Data)
		require.That(t, !strings.Contains(data, "demo-token") && !strings.Contains(data, "invalid character"), "raw frame or parser error reached UI")
		if e.Event == proto.EventSessionNotify {
			var n proto.Notify
			require.NoError(t, json.Unmarshal(e.Data, &n))
			if n.Level == "warning" && strings.Contains(n.Message, "skipped a frame") {
				warnings++
			}
		}
	}
	require.That(t, warnings == 1, "missing or repeated frame warning", warnings)
	requireSubmitBusy(w, w.submitParams(i, "not our turn"))
	f.control(t, i, `{"type":"agent_settled"}`)
	w.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy })
	q := w.submitParams(i, "after invalid frame")
	q.Thinking = "high"
	op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, q)
	require.That(t, op.OperationID == q.OperationID, op)
	w.waitPiTurn(op)
	meta := w.snapshot(i.Session).Meta
	require.That(t, meta.Thinking == "high" && meta.BindingEpoch == before.BindingEpoch, meta)
}

func TestPiOversizedFrameWire(t *testing.T) {
	e, m := controllerPi(t)
	h := m.Session
	e.submit(h, e.pi, "run", "/controller-hold", "accepted")
	ref := e.piControlRef(t)
	before := e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return len(s.Items) == 2 && s.Items[0].Text == "seed" && s.Items[1].Text == "/controller-hold"
	})
	start, ok := e.s.PendingPiHistory(h)
	require.That(t, ok && start != 0, "missing native start")

	// Only the oversized message_end carries the persisted answer. A later
	// delta must still be visible before the post-settlement history proof.
	e.control(t, ref, `{"type":"fixture_oversized_frame"}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"still live"}}`)
	live := e.w.until(h, 5*time.Second, func(s proto.Snapshot) bool {
		return len(s.Items) == 3 && s.Items[2].Text == "still live"
	})
	require.That(t, live.Meta.Phase == proto.PhaseLive && live.Meta.Busy && live.Meta.BindingEpoch == before.Meta.BindingEpoch &&
		live.Items[0].Text == "seed" && live.Items[1].Text == "/controller-hold" && e.op("run").State == "accepted", "lost live writer or prefix")
	gap, ok := e.s.PendingPiHistory(h)
	require.That(t, ok && gap > start, "skipped event did not invalidate history", start, gap)
	const want = "Pi stdout frame exceeds 272 MiB; skipped a frame, displayed history may be incomplete"
	notices := decodedWireEvents[proto.Notify](t, e.w.events, proto.EventSessionNotify)
	require.That(t, len(notices) == 1 && notices[0].Session == h && notices[0].Level == "warning" && notices[0].Message == want, notices)

	e.control(t, ref, `{"type":"agent_settled"}`)
	// The oversized message_end was skipped, so the live stream has no terminal
	// assistant evidence: never fabricate completion, but still recover history.
	waitFor(t, 5*time.Second, "terminal_unknown operation", func() bool {
		op := e.op("run")
		return op.State == "accepted" && op.Reason == "terminal_unknown"
	})
	after := e.w.until(h, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && s.Meta.SwitchState == "unknown" && e.s.SessionRefreshIdle(h) && len(s.Items) == 3 && s.Items[2].Text == "recovered"
	})
	require.That(t, after.Meta.BindingEpoch == before.Meta.BindingEpoch && after.Meta.MessageCount == 3 &&
		after.Items[0].Text == "seed" && after.Items[1].Text == "/controller-hold" && after.Items[2].Role == "assistant", "history did not recover in place")
}

func TestControllerPiInvalidFrameWire(t *testing.T) {
	e, m := controllerPi(t)
	e.submit(m.Session, e.pi, "run", "/controller-hold", "accepted")
	ref := e.piControlRef(t)
	before := e.w.snapshot(m.Session).Meta
	e.control(t, ref, invalidPiEvent, afterInvalidPiEvent)
	after := waitAfterInvalidFrame(t, e.w, m.Session)
	require.That(t, after.BindingEpoch == before.BindingEpoch && e.op("run").State == "accepted", "lost writer or changed receipt")
	e.control(t, ref,
		`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"after invalid frame"}]}}`,
		`{"type":"agent_settled"}`)
	e.await(t, "run", "completed")
}
