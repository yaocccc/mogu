package daemon_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"

	"github.com/yaocccc/mogu/internal/proto"
)

func TestReconcileRoutedPi(t *testing.T) {
	for _, mode := range []string{"restart", "persisted", "ack_first", "force", "replaced", "partial", "previous_turn_only"} {
		t.Run(mode, func(t *testing.T) {
			e := queueEdgeFixture(t)
			h := openEdgePi(e)
			// A published member is required. Unbound create recovery is separate.
			e.submit(h.Session, e.pi, "warm", "warm", h.SelectionVersion, "accepted")
			e.await(t, "warm", "completed")
			e.await(t, "pi-create", "bound")
			previous, err := os.ReadFile(h.File)
			if err != nil {
				t.Fatal(err)
			}
			msg := "/fixture-hold"
			if mode == "persisted" {
				e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h.Session, Force: true}, nil)
				t.Setenv("MOGU_TEST_BRIDGE", "unavailable")
				msg = "persisted reply"
			}
			e.submit(h.Session, e.pi, "before", msg, h.SelectionVersion, "accepted")
			if mode == "force" {
				e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h.Session, Force: true}, nil)
			} else {
				if mode == "persisted" {
					waitFor(t, 3*time.Second, "idle proof refused after native persistence", func() bool { return daemon.PiProbeRefused(e.s, h.LogicalID) })
				}
				e.stop()
				if mode == "previous_turn_only" {
					// Simulate exit before the new user or assistant entry was flushed.
					if err := os.WriteFile(h.File, previous, 0600); err != nil {
						t.Fatal(err)
					}
				}
				if mode == "persisted" {
					// This fixture uses sequence numbers as message timestamps. Give
					// both consumed input and terminal reply native wall-clock stamps.
					b, err := os.ReadFile(h.File)
					if err != nil {
						t.Fatal(err)
					}
					lines := bytes.Split(bytes.TrimSpace(b), []byte("\n"))
					for i, role := range []string{"user", "assistant"} {
						n := len(lines) - 2 + i
						var entry map[string]any
						if err = json.Unmarshal(lines[n], &entry); err != nil {
							t.Fatal(err)
						}
						if msg, ok := entry["message"].(map[string]any); !ok || msg["role"] != role {
							t.Fatalf("expected persisted %s, got %s", role, lines[n])
						}
						entry["timestamp"] = time.Now().UTC().Format(time.RFC3339Nano)
						lines[n], err = json.Marshal(entry)
						if err != nil {
							t.Fatal(err)
						}
					}
					if err = os.WriteFile(h.File, append(bytes.Join(lines, []byte("\n")), '\n'), 0600); err != nil {
						t.Fatal(err)
					}
				}
				t.Setenv("MOGU_TEST_BRIDGE", "")
				e.fixture, e.stop = recoveryDaemon(t, e.cfg)
				e.w = recoveryPeer(t, e.fixture)
				op := e.op("before")
				if op.State != "accepted" || op.Reason != "terminal_unknown" || op.Seq != 6 {
					t.Fatal(op)
				}
				negative := mode == "replaced" || mode == "partial"
				if negative {
					// Hold a sandbox lease so a valid cold reader opens without clearing the
					// fence. Replace/damage the file only after that reader is authenticated.
					release := externalLease(t, e.agent, h.File)
					var o proto.SessionOpened
					e.w.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: h.LogicalID}, &o)
					h = e.w.snapshot(o.Session.Session).Meta
					if op = e.op("before"); op.Reason != "terminal_unknown" {
						t.Fatal("busy lease certified the tail", op)
					}
					release()
				}
				switch mode {
				case "ack_first":
					e.w.call(proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: "before"}, &op)
					if op.State != "acknowledged" || op.Seq != 7 {
						t.Fatal(op)
					}
				case "replaced":
					b, err := os.ReadFile(h.File)
					if err != nil {
						t.Fatal(err)
					}
					p := filepath.Join(filepath.Dir(h.File), "replacement")
					if err = os.WriteFile(p, b, 0600); err != nil {
						t.Fatal(err)
					}
					if err = os.Rename(p, h.File); err != nil {
						t.Fatal(err)
					}
				case "partial":
					f, err := os.OpenFile(h.File, os.O_WRONLY|os.O_APPEND, 0)
					if err != nil {
						t.Fatal(err)
					}
					if _, err = f.WriteString(`{"type":"message"`); err != nil {
						t.Fatal(err)
					}
					if err = f.Close(); err != nil {
						t.Fatal(err)
					}
				}
				if negative {
					submit := proto.SubmitParams{Session: h.Session, RouteID: e.pi, OperationID: "after", Intent: "next", ExpectedSelectionVersion: &h.SelectionVersion, Text: "blocked"}
					for _, method := range []string{proto.MethodSessionSubmit, proto.MethodSessionResumePending} {
						er := e.w.wait(e.w.send(method, submit), nil)
						if er == nil || er.Code != proto.CodeUnavailable || er.Reason != "reconciliation_required" {
							t.Fatal(method, er)
						}
					}
					if op = e.op("before"); op.State != "accepted" || op.Reason != "terminal_unknown" {
						t.Fatal(op)
					}
					_, msgs := e.piCalls(t)
					if !slices.Equal(msgs, []string{"warm", msg}) {
						t.Fatal(msgs)
					}
					return
				}
				var o proto.SessionOpened
				e.w.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: h.LogicalID}, &o)
				h = e.w.snapshot(o.Session.Session).Meta
			}
			switch mode {
			case "persisted":
				e.await(t, "before", "completed")
			case "ack_first":
				// No resume or manual unblock is needed.
				if op := e.op("before"); op.State != "acknowledged" {
					t.Fatal(op)
				}
			default:
				if op := e.await(t, "before", "failed"); op.Reason != "interrupted" {
					t.Fatal(op)
				}
			}
			if mode == "force" {
				var o proto.SessionOpened
				e.w.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: h.LogicalID}, &o)
				h = e.w.snapshot(o.Session.Session).Meta
			}
			if m := e.w.snapshot(h.Session).Meta; m.QueuePaused || len(m.PendingOperations) != 0 {
				t.Fatal(m)
			}
			e.submit(h.Session, e.pi, "after", "new", h.SelectionVersion, "accepted")
			e.await(t, "after", "completed")
			_, msgs := e.piCalls(t)
			if !slices.Equal(msgs, []string{"warm", msg, "new"}) {
				t.Fatal(msgs)
			}
		})
	}
}

func TestRoutedPiPauseAndSeq(t *testing.T) {
	for _, queued := range []bool{false, true} {
		name := "empty"
		if queued {
			name = "queued"
		}
		t.Run(name, func(t *testing.T) {
			e := queueEdgeFixture(t)
			h := openEdgePi(e)
			e.submit(h.Session, e.pi, "first", "/fixture-hold", h.SelectionVersion, "accepted")
			if queued {
				e.submit(h.Session, e.pi, "second", "second", h.SelectionVersion, "queued")
			}
			e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: h.Session}, nil)
			e.await(t, "first", "failed")
			if !queued {
				e.submit(h.Session, e.pi, "second", "second", h.SelectionVersion, "accepted")
			} else {
				e.submit(h.Session, e.pi, "third", "third", h.SelectionVersion, "queued")
				m := e.w.snapshot(h.Session).Meta
				if !m.QueuePaused || len(m.PendingOperations) != 2 || m.PendingOperations[0].Seq != 2 || m.PendingOperations[1].Seq != 2 {
					t.Fatal(m)
				}
				e.w.call(proto.MethodSessionResumePending, proto.SessionRef{Session: h.Session}, nil)
			}
			if op := e.await(t, "second", "completed"); op.Seq != 8 {
				t.Fatal(op)
			}
			if queued {
				e.await(t, "third", "completed")
				var seq []uint64
				for _, ev := range e.w.events {
					var op proto.OperationStatus
					if ev.Event == proto.EventSessionOperationChanged && json.Unmarshal(ev.Data, &op) == nil && op.OperationID == "second" {
						seq = append(seq, op.Seq)
					}
				}
				if !slices.Equal(seq, []uint64{2, 3, 5, 8}) {
					t.Fatal(seq)
				}
			}
		})
	}
}

func TestHiddenRoutedLive(t *testing.T) {
	e := queueEdgeFixture(t)
	b := recoveryPeer(t, e.fixture)
	var o proto.SessionOpened
	e.w.call(proto.MethodSessionNew, proto.SessionNewParams{Cwd: e.root, RouteID: e.cx, CreationID: "cx-create"}, &o)
	m := e.w.snapshot(o.Session.Session).Meta
	if m.File != "" {
		t.Fatal(m)
	}
	ref := proto.LogicalRef{LogicalID: m.LogicalID}
	for _, hide := range []bool{true, false} {
		method := proto.MethodSessionsRestore
		if hide {
			method = proto.MethodSessionsHide
		}
		b.events = nil
		e.w.call(method, ref, nil)
		rows := liveList(b)
		if len(rows) != 1 || rows[0].Hidden != hide || rows[0].LogicalID != ref.LogicalID {
			t.Fatal(rows)
		}
		var changed, live bool
		for _, ev := range b.events {
			if ev.Event == proto.EventSessionsChanged {
				changed = true
			}
			if ev.Event == proto.EventSessionsLive {
				var v proto.SessionsLive
				if json.Unmarshal(ev.Data, &v) == nil && len(v.Sessions) == 1 && v.Sessions[0].Hidden == hide {
					live = true
				}
			}
		}
		if !changed || !live {
			t.Fatal("missing visibility broadcasts", changed, live)
		}
		for _, hidden := range []bool{false, true} {
			var ls proto.SessionsListResult
			b.call(proto.MethodSessionsList, proto.SessionsListParams{Hidden: hidden}, &ls)
			if slices.ContainsFunc(ls.Sessions, func(r proto.SessionSummary) bool { return r.LogicalID == ref.LogicalID }) != (hidden == hide) {
				t.Fatal(ls)
			}
		}
		if s := e.w.snapshot(m.Session); s.Meta.Hidden != hide || s.Meta.LogicalID != ref.LogicalID {
			t.Fatal(s.Meta)
		}
	}
}
