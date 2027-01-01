//go:build linux

package daemon_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiDeleteReconcilesColdTurn(t *testing.T) {
	for _, address := range []string{"file", "logical", "archived"} {
		t.Run(address, func(t *testing.T) {
			e := piEdgeFixture(t)
			m := e.warmPi(t, "warm", "warm")
			e.awaitPublished(t, m.Session)
			e.submit(m.Session, e.pi, "held", "/fixture-hold", "accepted")
			pid, _ := e.piCalls(t)
			e.stop()
			restartEdge(t, &e)
			del := proto.SessionsDeleteParams{File: m.File}
			switch address {
			case "logical":
				del = proto.SessionsDeleteParams{LogicalID: m.LogicalID}
			case "archived":
				e.w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: m.LogicalID}, nil)
				del = proto.SessionsDeleteParams{ArchivedID: m.LogicalID}
			}
			e.w.call(proto.MethodSessionsDeletePreview, del, nil)
			op := e.op("held")
			require.That(t, op.State == "accepted" && op.Reason == "terminal_unknown", op)

			// Deleting from the sidebar should not require opening the session first.
			e.w.call(proto.MethodSessionsDelete, del, nil)
			requireMemberDeleted(t, m.File)
			requirePiGone(t, e.w, m.LogicalID)
			op = e.op("held")
			require.That(t, op.State == "failed" && op.Reason == "interrupted", op)
			last, inputs := e.piCalls(t)
			require.That(t, last == pid && slices.Equal(inputs, []string{"warm", "/fixture-hold"}), last, inputs)
		})
	}
}

func TestSecondaryPiDeleteReconcilesColdFence(t *testing.T) {
	e, m := controllerPi(t)
	e.submit(m.Session, e.pi, "held", "/controller-hold", "accepted")
	e.stop()
	restartEdge(t, &e)
	// Acknowledgement alone cannot release the tail fence.
	release := daemon.HoldWriterCleanup(t, e.s, "secondary")
	ack := callResult[proto.OperationStatus](e.w, proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: "held"})
	del := proto.SessionsDeleteParams{LogicalID: m.LogicalID, Force: true}
	e.w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, del)
	release()
	del.Force = false
	e.w.call(proto.MethodSessionsDelete, del, nil)
	requirePiGone(t, e.w, m.LogicalID)
	require.That(t, ack.State == "acknowledged" && e.op("held") == ack, ack)
	e.requirePiInputs(t, "/controller-hold")
}

func TestPiDeletePreservesUnresolvedColdTurn(t *testing.T) {
	for _, mode := range []string{"unknown", "partial"} {
		t.Run(mode, func(t *testing.T) {
			e := piEdgeFixture(t)
			m := e.warmPi(t, "warm", "warm")
			e.awaitPublished(t, m.Session)
			msg, state := "/fixture-hold", "accepted"
			if mode == "unknown" {
				msg, state = "/crash-fixture", "unknown"
			}
			e.submit(m.Session, e.pi, "held", msg, state)
			e.stop()
			if mode == "partial" {
				appendNativeFixture(t, m.File, `{"type":"message"`)
			}
			restartEdge(t, &e)
			op := e.op("held")
			require.That(t, op.State == state && (state == "unknown" || op.Reason == "terminal_unknown"), op)
			before, err := os.ReadFile(m.File)
			require.NoError(t, err)
			requireDeleteReason(t, e.w, proto.SessionsDeleteParams{File: m.File, Force: true}, "native_mutation_unavailable")
			after, err := os.ReadFile(m.File)
			require.NoError(t, err)
			require.That(t, bytes.Equal(before, after) && e.op("held") == op, "changed history or receipt", op)
			e.requirePiInputs(t, "warm", msg)
		})
	}
}

func TestPiDeleteRequiresConfirmedIdle(t *testing.T) {
	for i, name := range []string{"first", "secondary"} {
		t.Run(name, func(t *testing.T) {
			p := piScenarioFixture(t, "NewSend", i)
			m := p.turn("warm", "warm").Meta
			path := p.writerFile()
			before, err := os.ReadFile(path)
			require.NoError(t, err)
			pid, _ := p.piCalls(t)
			require.That(t, pid > 0 && alive(pid), pid)
			// Use the client's address, not the writer's private path.
			del := proto.SessionsDeleteParams{File: m.File}
			if m.File == "" {
				require.That(t, m.NativeDelete && m.LogicalID != "", m)
				del.LogicalID = m.LogicalID
			}
			require.That(t, (del.File != "") == (i == 0), del)
			require.NoError(t, os.WriteFile(filepath.Join(p.root, "hold-controller-idle"), nil, 0600))
			for _, force := range []bool{false, true} {
				del.Force = force
				refusal := p.call(proto.MethodSessionsDelete, del, nil)
				require.That(t, refusal != nil && refusal.Code == proto.CodeBusy, del, refusal)
				after, err := os.ReadFile(path)
				require.NoError(t, err)
				require.That(t, bytes.Equal(before, after) && alive(pid), "changed history or stopped writer", del)
				current, inputs := p.piCalls(t)
				require.That(t, current == pid && slices.Equal(inputs, []string{"warm"}), current, inputs)
			}
		})
	}
}
