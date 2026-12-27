package daemon_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func appendNativeFixture(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	_, err = f.WriteString(text)
	require.NoError(t, f.Close())
	require.NoError(t, err)
}

func TestReconcileRoutedPi(t *testing.T) {
	for _, mode := range []string{"restart", "persisted", "ack_first", "force", "replaced", "partial", "previous_turn_only"} {
		t.Run(mode, func(t *testing.T) {
			e := piEdgeFixture(t)
			// A published member is required. Unbound create recovery is separate.
			h := e.warmPi(t, "warm", "warm")
			e.awaitPublished(t, h.Session)
			previous, err := os.ReadFile(h.File)
			require.NoError(t, err)
			msg := "/fixture-hold"
			if mode == "persisted" {
				e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h.Session, Force: true}, nil)
				t.Setenv("MOGU_TEST_PI_ACK", "gated")
				msg = "persisted reply"
			}
			e.submit(h.Session, e.pi, "before", msg, "accepted")
			if mode == "force" {
				e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h.Session, Force: true}, nil)
			} else {
				if mode == "persisted" {
					// Gate only after dispatch: get_state also checks admission.
					gate := filepath.Join(e.root, "hold-controller-idle")
					require.NoError(t, os.WriteFile(gate, nil, 0600))
					pid, _ := e.piCalls(t)
					e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)}, `{"type":"fixture_release_stream"}`)
					waitFor(t, 3*time.Second, "idle proof refused after native persistence", func() bool { return daemon.PiProbeRefused(e.s, h.LogicalID) })
				}
				e.stop()
				if mode == "previous_turn_only" {
					// Simulate exit before the new user or assistant entry was flushed.
					require.NoError(t, os.WriteFile(h.File, previous, 0600))
				}
				if mode == "persisted" {
					require.NoError(t, os.Remove(filepath.Join(e.root, "hold-controller-idle")))
					t.Setenv("MOGU_TEST_PI_ACK", "")
					// This fixture uses sequence numbers as message timestamps. Give
					// both consumed input and terminal reply native wall-clock stamps.
					b, err := os.ReadFile(h.File)
					require.NoError(t, err)
					lines := bytes.Split(bytes.TrimSpace(b), []byte("\n"))
					for i, role := range []string{"user", "assistant"} {
						n := len(lines) - 2 + i
						var entry map[string]any
						require.NoError(t, json.Unmarshal(lines[n], &entry))
						msg, ok := entry["message"].(map[string]any)
						require.Thatf(t, ok && msg["role"] == role, "expected persisted %s, got %s", role, lines[n])
						entry["timestamp"] = time.Now().UTC().Format(time.RFC3339Nano)
						lines[n], err = json.Marshal(entry)
						require.NoError(t, err)
					}
					require.NoError(t, os.WriteFile(h.File, append(bytes.Join(lines, []byte("\n")), '\n'), 0600))
				}
				restartEdge(t, &e)
				op := e.op("before")
				require.That(t, op.State == "accepted" && op.Reason == "terminal_unknown" && op.Seq == 6, op)
				negative := mode == "replaced" || mode == "partial"
				if negative {
					// Delay reconciliation until the cold reader has selected the
					// original file. Only then replace or damage its history.
					release := daemon.HoldWriterCleanup(t, e.s, "pi")
					h = coldEdge(t, e, h.LogicalID)
					op = e.op("before")
					require.That(t, op.Reason == "terminal_unknown", "pending cleanup certified the tail", op)
					release()
				}
				switch mode {
				case "ack_first":
					e.w.call(proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: "before"}, &op)
					require.That(t, op.State == "acknowledged" && op.Seq == 7, op)
				case "replaced":
					b, err := os.ReadFile(h.File)
					require.NoError(t, err)
					p := filepath.Join(filepath.Dir(h.File), "replacement")
					require.NoError(t, os.WriteFile(p, b, 0600))
					require.NoError(t, os.Rename(p, h.File))
				case "partial":
					appendNativeFixture(t, h.File, `{"type":"message"`)
				}
				if negative {
					submit := proto.SubmitParams{Session: h.Session, RouteID: e.pi, OperationID: "after", Text: "blocked"}
					var refused proto.OperationStatus
					er := e.w.wait(e.w.send(proto.MethodSessionSubmit, submit), &refused)
					if mode == "replaced" {
						require.That(t, er != nil && er.Code == proto.CodeNotFound && er.NotDelivered, er)
						e.w.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: submit.OperationID})
					} else {
						require.That(t, er == nil && refused.State == "failed" && refused.NotDelivered && refused.Reason == "writer_unavailable", er, refused)
					}
					op = e.op("before")
					require.That(t, op.State == "accepted" && op.Reason == "terminal_unknown", op)
					e.requirePiInputs(t, "warm", msg)
					return
				}
				h = coldEdge(t, e, h.LogicalID)
			}
			switch mode {
			case "persisted":
				e.await(t, "before", "completed")
			case "ack_first":
				// No resume or manual unblock is needed.
				op := e.op("before")
				require.That(t, op.State == "acknowledged", op)
			default:
				op := e.await(t, "before", "failed")
				require.That(t, op.Reason == "interrupted", op)
			}
			if mode == "force" {
				h = coldEdge(t, e, h.LogicalID)
			}
			m := e.w.snapshot(h.Session).Meta
			require.That(t, m.SwitchState != "unknown" && len(m.PendingOperations) == 0, m)
			e.submitCompleted(t, h.Session, e.pi, "after", "new")
			e.requirePiInputs(t, "warm", msg, "new")
		})
	}
}

func TestRoutedPiDeliveryAndSeq(t *testing.T) {
	for _, name := range []string{"idle", "active"} {
		t.Run(name, func(t *testing.T) {
			e := piEdgeFixture(t)
			h := openEdgePi(e)
			e.submit(h.Session, e.pi, "first", "/fixture-hold", "accepted")
			in := localInput(h, e.pi, "second", "second")
			var streaming []int
			if name == "active" {
				op := e.local(in)
				require.That(t, op.State == "completed" && op.Seq == 8, op)
				m := e.w.snapshot(h.Session).Meta
				require.That(t, m.Busy && len(m.PendingOperations) == 1 && m.PendingOperations[0] == e.op("first"), m)
				streaming = []int{1}
			}
			e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: h.Session}, nil)
			first := e.await(t, "first", "failed")
			require.That(t, first.Reason == "interrupted" && first.Seq == 8, first)
			if name == "idle" {
				e.submit(h.Session, e.pi, "second", in.Text, "accepted")
			}
			op := e.await(t, "second", "completed")
			require.That(t, op.Seq == 8 && e.local(in) == op, op)
			e.submitCompleted(t, h.Session, e.pi, "third", "third")
			var seq []uint64
			for _, event := range decodedWireEvents[proto.OperationStatus](t, e.w.events, proto.EventSessionOperationChanged) {
				if event.OperationID == in.OperationID {
					seq = append(seq, event.Seq)
				}
			}
			require.That(t, slices.Equal(seq, []uint64{3, 5, 8}), seq)
			e.requirePiDelivery(t, []string{"/fixture-hold", in.Text, "third"}, streaming...)
		})
	}
}

func TestHiddenRoutedLive(t *testing.T) {
	e := queueEdgeFixture(t)
	b := recoveryPeer(t, e.fixture)
	m := e.w.snapshot(e.newEdgeSession(e.cx, "cx-create").Session).Meta
	require.That(t, m.File == "", m)
	ref := proto.LogicalRef{LogicalID: m.LogicalID}
	for _, hide := range []bool{true, false} {
		method := proto.MethodSessionsRestore
		if hide {
			method = proto.MethodSessionsHide
		}
		b.events = nil
		e.w.call(method, ref, nil)
		rows := liveList(b)
		require.That(t, len(rows) == 1 && rows[0].Hidden == hide && rows[0].LogicalID == ref.LogicalID, rows)
		changed := hasEvent(b.events, proto.EventSessionsChanged)
		live := slices.ContainsFunc(decodedWireEvents[proto.SessionsLive](t, b.events, proto.EventSessionsLive), func(v proto.SessionsLive) bool {
			return len(v.Sessions) == 1 && v.Sessions[0].Hidden == hide
		})
		require.That(t, changed && live, "missing visibility broadcasts", changed, live)
		for _, hidden := range []bool{false, true} {
			ls := callResult[proto.SessionsListResult](b, proto.MethodSessionsList, proto.SessionsListParams{Hidden: hidden})
			require.That(t, slices.ContainsFunc(ls.Sessions, func(r proto.SessionSummary) bool { return r.LogicalID == ref.LogicalID }) == (hidden == hide), ls)
		}
		s := e.w.snapshot(m.Session)
		require.That(t, s.Meta.Hidden == hide && s.Meta.LogicalID == ref.LogicalID, s.Meta)
	}
}

func openEdgePi(e edgeFixture) proto.SessionMeta {
	return e.w.snapshot(e.newEdgeSession(e.pi, "pi-create").Session).Meta
}

// warmPi completes the first turn and returns the original selection.
func (e edgeFixture) warmPi(t *testing.T, id, text string) proto.SessionMeta {
	t.Helper()
	m := openEdgePi(e)
	e.submitCompleted(t, m.Session, e.pi, id, text)
	return m
}

func TestRoutedPiHandledPromptCompletes(t *testing.T) {
	e := piEdgeFixture(t)
	h := openEdgePi(e)
	e.submit(h.Session, e.pi, "extension", "/fixture-handled", "completed")
	require.That(t, e.op("extension").State == "completed")
	e.submitCompleted(t, h.Session, e.pi, "normal", "plain")
	m := e.w.snapshot(h.Session).Meta
	require.That(t, !m.Busy && m.SwitchState != "unknown" && len(m.PendingOperations) == 0, m)
}

func TestRoutedPiStartedAckOrdering(t *testing.T) {
	t.Setenv("MOGU_TEST_PI_ACK", "started")
	e := piEdgeFixture(t)
	h := openEdgePi(e)
	e.submit(h.Session, e.pi, "first", "/fixture-hold", "accepted")
	e.submit(h.Session, e.pi, "second", "second", "completed")
	e.submit(h.Session, e.pi, "third", "third", "completed")
	e.requirePiDelivery(t, []string{"/fixture-hold", "second", "third"}, 1, 2)
	require.That(t, e.op("first").State == "accepted" && e.w.snapshot(h.Session).Meta.Busy, "injection settled root turn")
	e.settle(t)
	for _, id := range []string{"first", "second", "third"} {
		e.await(t, id, "completed")
	}
	e.submitCompleted(t, h.Session, e.pi, "again", "again")
	e.requirePiDelivery(t, []string{"/fixture-hold", "second", "third", "again"}, 1, 2)
	m := e.w.snapshot(h.Session).Meta
	require.That(t, len(m.PendingOperations) == 0, m)
}
