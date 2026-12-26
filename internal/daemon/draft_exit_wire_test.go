//go:build linux

package daemon_test

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiStoppedDraftNeedsReadableTail(t *testing.T) {
	t.Parallel()
	for i, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			p := piScenarioFixture(t, "NewSend", i)
			file := p.writerFile()
			m := p.w.snapshot(p.h).Meta
			in, e := p.submit("late", "next", "/controller-late-start")
			require.That(t, e == nil && in.State == "accepted", e, in)
			// The structure is sufficient for the display reader, but the
			// independent turn reader cannot account for this other branch.
			f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0)
			require.NoError(t, err)
			_, err = f.WriteString(`{"type":"message","id":"nested","parentId":null,"parentToolCallId":"tool","message":{"role":"assistant","content":[],"stopReason":{}}}` + "\n" +
				`{"type":"session_info","id":"tip","parentId":null,"name":"draft"}` + "\n")
			require.NoError(t, err)
			require.NoError(t, f.Close())
			before, err := os.ReadFile(file)
			require.NoError(t, err)
			p.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h, Force: true}, nil)
			create, late := p.op("create"), p.op("late")
			require.That(t, create.State == "create_unknown" && late.State == "accepted" && late.Reason == "terminal_unknown", create, late)
			p.observer.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: m.LogicalID})
			after, err := os.ReadFile(file)
			require.NoError(t, err)
			_, sent := p.piCalls(t)
			require.That(t, bytes.Equal(before, after) && slices.Equal(sent, []string{"/controller-late-start"}), sent)
		})
	}
}

func TestPiFailedDraftAfterRetirement(t *testing.T) {
	t.Parallel()
	p := piScenarioFixture(t, "NewSend", 0)
	file := p.writerFile()
	header, err := os.ReadFile(file)
	require.NoError(t, err)
	m := p.w.snapshot(p.h).Meta
	in, e := p.submit("late", "next", "/controller-late-start")
	require.That(t, e == nil && in.State == "accepted", e, in)
	p.emit(`{"type":"fixture_exit","mode":"shell"}`)
	for {
		patch := readWireEvent[proto.Patch](p.observer, proto.EventSessionPatch)
		if patch.Session == p.h && patch.Meta != nil && patch.Meta.Phase == proto.PhaseFailed {
			require.That(t, patch.Meta.Error != "", "missing failure")
			break
		}
	}
	v := proto.SessionRef{Session: p.h}
	p.w.call(proto.MethodSessionUnsubscribe, v, nil)
	p.observer.call(proto.MethodSessionUnsubscribe, v, nil)
	// Prove the failed actor really retired before the acknowledgement.
	p.w.fails(proto.CodeNotFound, proto.MethodSessionSubscribe, v)
	late := p.op("late")
	require.That(t, late.State == "accepted" && late.Reason == "terminal_unknown", late)
	ack := callResult[proto.OperationStatus](p.w, proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: "late"})
	require.That(t, ack.State == "acknowledged" && ack.NativeReceipt == "", ack)
	d := p.op("create")
	idx, err := catalog.Open(p.cfg.StateDir, backend.IndexFormat())
	require.NoError(t, err)
	defer idx.Close()
	ref, memberErr := idx.NativeRef(t.Context(), m.LogicalID)
	tailErr := idx.CheckTail(t.Context(), m.LogicalID)
	after, err := os.ReadFile(file)
	require.NoError(t, err)
	_, sent := p.piCalls(t)
	require.That(t, bytes.Equal(header, after) && slices.Equal(sent, []string{"/controller-late-start"}), sent)
	require.That(t, d.State != "bound" && memberErr == nil && !ref.Present() && errors.Is(tailErr, catalog.ErrUnresolved), d, ref, memberErr, tailErr)
	other := p.newEdgeSession(p.pi, "unrelated")
	require.That(t, other.Session != "" && other.LogicalID != m.LogicalID, other)
}

func TestPiStoppedDraftReclaim(t *testing.T) {
	t.Parallel()
	for i, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			p := piScenarioFixture(t, "NewSend", i)
			m := p.w.snapshot(p.h).Meta
			file := p.writerFile()
			header, err := os.ReadFile(file)
			require.NoError(t, err)
			id := p.w.send(proto.MethodSessionSubmit, localInput(m, p.pi, "late", "/controller-before-ack"))
			waitFor(t, 3*time.Second, "pending native prompt", func() bool {
				_, sent := p.piCalls(t)
				return slices.Equal(sent, []string{"/controller-before-ack"})
			})
			p.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h, Force: true}, nil)
			var reply proto.OperationStatus
			p.w.mustWait(id, &reply)
			require.That(t, reply.State == "unknown" && p.op("create").State == "create_unknown", reply, p.op("create"))
			late := proto.OperationRef{OperationID: "late"}
			v := proto.SessionNewParams{Cwd: p.root, CreationID: "create", RouteID: p.pi}
			p.observer.fails(proto.CodeUnavailable, proto.MethodOperationsAcknowledge, late)
			p.observer.fails(proto.CodeUnavailable, proto.MethodSessionNew, v)
			require.NoError(t, p.w.c.CloseNow())
			p.w = recoveryPeer(t, p.fixture)
			changed := v
			changed.Thinking = "different"
			p.w.fails(proto.CodeConflict, proto.MethodSessionNew, changed)
			p.w.fails(proto.CodeUnavailable, proto.MethodOperationsAcknowledge, late)
			var opened proto.SessionOpened
			waitFor(t, 3*time.Second, "stopped creator disconnect", func() bool {
				e := p.w.wait(p.w.send(proto.MethodSessionNew, v), &opened)
				require.That(t, e == nil || e.Reason == "identity_pending", e)
				return e == nil
			})
			same := opened.Session
			require.That(t, same.Session == p.h && same.LogicalID == m.LogicalID && same.NativeID == m.NativeID &&
				same.Phase == proto.PhaseCold && same.ReadOnly, same)
			p.observer.fails(proto.CodeUnavailable, proto.MethodOperationsAcknowledge, late)
			require.That(t, p.op("late") == reply && p.op("create").State == "create_unknown")
			ack := callResult[proto.OperationStatus](p.w, proto.MethodOperationsAcknowledge, late)
			require.That(t, ack.State == "acknowledged" && ack.NativeReceipt == "" && p.op("create").State == "bound", ack, p.op("create"))
			shared := callResult[proto.SessionOpened](p.observer, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: m.LogicalID}).Session
			require.That(t, shared.LogicalID == m.LogicalID && shared.NativeID == m.NativeID && shared.Phase == proto.PhaseCold && !shared.ReadOnly, shared)
			require.That(t, callResult[proto.OperationStatus](p.observer, proto.MethodOperationsAcknowledge, late) == ack)
			after, err := os.ReadFile(file)
			require.NoError(t, err)
			_, sent := p.piCalls(t)
			require.That(t, bytes.Equal(header, after) && slices.Equal(sent, []string{"/controller-before-ack"}) && len(p.journal("start")) == 1, sent)
		})
	}
}
