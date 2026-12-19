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
		require.That(t, s.Meta.Phase == proto.PhaseLive && !s.Meta.QueuePaused && len(s.Meta.Dialogs) == 0, s.Meta.Phase, s.Meta.Error)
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
	f.control(t, i, `{"type":"agent_settled"}`)
	w.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy })
	q := submitParams(i, "after invalid frame")
	q.LocalRoute, q.Thinking = true, "high"
	op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, q)
	require.That(t, op.OperationID == q.OperationID, op)
	w.waitPiTurn(op)
	meta := w.snapshot(i.Session).Meta
	require.That(t, meta.Thinking == "high" && meta.BindingEpoch == before.BindingEpoch, meta)
}

func TestControllerPiInvalidFrameWire(t *testing.T) {
	e, m := controllerPi(t)
	e.submit(m.Session, e.pi, "run", "/controller-hold", m.SelectionVersion, "accepted")
	ref := e.piControlRef(t)
	before := e.w.snapshot(m.Session).Meta
	e.control(t, ref, invalidPiEvent, afterInvalidPiEvent)
	after := waitAfterInvalidFrame(t, e.w, m.Session)
	require.That(t, after.BindingEpoch == before.BindingEpoch && e.op("run").State == "accepted", "lost writer or changed receipt")
	e.control(t, ref, `{"type":"agent_settled"}`)
	e.await(t, "run", "completed")
}
