//go:build linux

package daemon_test

import (
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiDraftAcknowledgeWire(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			p := piScenarioFixture(t, "NewSend", i)
			m := p.view.Meta
			require.That(t, m.ReadOnly && m.Phase == proto.PhaseLive, m)

			// Seed a lost reply and a queued successor without appending a
			// native turn (which could publish the draft before the request).
			ctx := t.Context()
			idx, err := catalog.Open(p.cfg.StateDir, backend.IndexFormat())
			require.NoError(t, err)
			defer idx.Close()
			row, err := idx.Get(ctx, m.LogicalID)
			require.NoError(t, err)
			for _, id := range []string{"lost", "later"} {
				_, fresh, err := idx.RegisterOperation(ctx, catalog.Operation{
					ID: id, LogicalID: row.ID, Route: row.SelectedRoute, Version: row.SelectionVersion,
					Thinking: row.Thinking, Intent: "next", State: "queued",
				}, []byte(id))
				require.That(t, err == nil && fresh, id, err)
			}
			_, err = idx.AdvanceOperation(ctx, "lost", "queued", "send_attempting", "", "")
			require.NoError(t, err)
			_, err = idx.AdvanceOperation(ctx, "lost", "send_attempting", "unknown", "", "writer_closed")
			require.NoError(t, err)

			ref := proto.OperationRef{OperationID: "lost"}
			before := callResult[proto.OperationStatus](p.observer, proto.MethodOperationsGet, ref)
			queued := p.op("later")
			require.That(t, before.State == "unknown" && before.Seq == 4 && queued.State == "queued", before, queued)
			require.That(t, errors.Is(idx.CheckTail(ctx, row.ID), catalog.ErrUnresolved))
			var reply proto.OperationStatus
			e := p.observer.wait(p.observer.send(proto.MethodOperationsAcknowledge, ref), &reply)
			after := p.op("lost")
			if e == nil || e.Code != proto.CodeUnavailable || e.Reason != "identity_pending" || after != before {
				t.Fatalf("read-only acknowledgement: error=%v reply=%+v before=%+v after=%+v", e, reply, before, after)
			}
			current := p.observer.snapshot(p.h).Meta
			require.That(t, current.ReadOnly && current.QueuePaused == m.QueuePaused && maps.Equal(current.QueuedPreviews, m.QueuedPreviews) &&
				slices.Equal(current.PendingOperations, m.PendingOperations) && p.op("later") == queued, current)
			turns, err := idx.TurnCandidates(ctx, row.ID)
			require.That(t, err == nil && len(turns) == 0 && errors.Is(idx.CheckTail(ctx, row.ID), catalog.ErrUnresolved), turns, err)

			// The same connection becomes eligible only after creator adoption.
			require.NoError(t, p.w.c.CloseNow())
			v := proto.SessionNewParams{Cwd: p.root, CreationID: "create", RouteID: p.pi}
			waitFor(t, 3*time.Second, "creator adoption", func() bool {
				info := callResult[proto.SessionOpened](p.observer, proto.MethodSessionNew, v).Session
				return info.Session == p.h && !info.ReadOnly
			})
			for range 2 {
				ack := callResult[proto.OperationStatus](p.observer, proto.MethodOperationsAcknowledge, ref)
				require.That(t, ack.State == "acknowledged" && ack.Seq == 7 && ack.NativeReceipt == "", ack)
			}
			turns, err = idx.TurnCandidates(ctx, row.ID)
			require.That(t, err == nil && len(turns) == 1 && turns[0].ID == "lost" && errors.Is(idx.CheckTail(ctx, row.ID), catalog.ErrUnresolved), turns, err)
			p.w = p.observer
			require.That(t, p.op("later") == queued && p.op("create").State == "creating")
			changes := 0
			for _, f := range p.observer.events {
				if f.Event == proto.EventSessionOperationChanged {
					changes++
				}
			}
			_, inputs := p.piCalls(t)
			require.That(t, changes == 1 && len(inputs) == 0 && len(p.journal("start")) == 1, changes, inputs)
		})
	}
}
