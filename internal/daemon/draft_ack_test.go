package daemon

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestFailedOpenStorageVerdict(t *testing.T) {
	idx, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	defer idx.Close()
	s := &Server{ctx: t.Context(), index: idx}
	for _, tc := range []struct {
		want string
		err  error
	}{
		{"not_written", driver.ErrCreateNotWritten},
		{"create_unknown", errors.Join(driver.ErrCreateNotWritten, driver.ErrUnconfirmedExit)},
	} {
		intent := catalog.Intent{OperationID: tc.want, Instance: "local", Kind: "fake", Namespace: "test", CWD: t.TempDir()}
		_, err := idx.BeginCreate(t.Context(), intent)
		require.NoError(t, err)
		s.recordFailedOpen(intent.OperationID, nil, tc.err)
		o, err := idx.Operation(t.Context(), intent.OperationID)
		require.That(t, err == nil && o.State == tc.want, tc.want, o.State, err)
	}
}

// Hold the actor job after lookup. Neither a former creator nor an unregistered
// actor can authorize an acknowledgement from that earlier snapshot.
func TestDraftAcknowledgeRechecksOwner(t *testing.T) {
	ctx := t.Context()
	idx, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	defer idx.Close()
	intent := catalog.Intent{OperationID: "create", Instance: "local", Kind: "pi", Namespace: t.TempDir(), CWD: t.TempDir(), ReservedPath: "draft.jsonl"}
	d, err := idx.BeginCreate(ctx, intent)
	require.NoError(t, err)
	// Only submit receipts can reach the actor through acknowledge.
	_, _, err = idx.RegisterOperation(ctx, catalog.Operation{
		ID: "lost", LogicalID: d.ID, Route: "route", Intent: "next",
	}, []byte("lost"))
	require.NoError(t, err)
	registered, _, err := idx.RegisterOperation(ctx, catalog.Operation{
		ID: "later", LogicalID: d.ID, Route: "route", Intent: "next",
	}, []byte("later"))
	require.NoError(t, err)
	_, err = idx.AdvanceOperation(ctx, "lost", "registered", "send_attempting", "", "")
	require.NoError(t, err)
	lost, err := idx.AdvanceOperation(ctx, "lost", "send_attempting", "unknown", "", "writer_closed")
	require.NoError(t, err)
	require.NoError(t, idx.MarkCreateUnknown(ctx, intent.OperationID))
	before, err := idx.Operation(ctx, intent.OperationID)
	require.That(t, err == nil && before.State == "create_unknown", before, err)

	s := &Server{ctx: ctx, index: idx, opening: make(map[string]chan struct{})}
	first, disconnect := context.WithCancel(ctx)
	defer disconnect()
	creator := &peer{ctx: first, device: "same"}
	h := newHandle(s, "", intent.CWD)
	h.logicalID, h.phase = d.ID, proto.PhaseLive
	h.creation = &sessionCreation{op: intent.OperationID, creator: creator}
	h.cacheOperation(before)
	h.cacheOperation(lost)
	h.cacheOperation(registered)
	pending := slices.Clone(h.routes.pending)
	later := &routeInput{op: registered}
	h.routes.sending = later
	s.handles = map[string]*handle{h.id: h}

	for _, reason := range []string{"identity_pending", "binding_changed"} {
		result := make(chan error, 1)
		go func(p *peer) {
			_, err := s.acknowledge(p, lost.ID)
			result <- err
		}(h.creation.creator)
		job := nextCodexPost(t, h)
		if reason == "identity_pending" {
			disconnect()
			next := *h.creation
			next.creator = &peer{ctx: ctx, device: creator.device}
			h.creation = &next
		} else {
			s.remove(h)
		}
		job()
		var denied *proto.Error
		err := <-result
		require.That(t, errors.As(err, &denied) && denied.Code == proto.CodeUnavailable && denied.Reason == reason, reason, err)
		submit, err := idx.Operation(ctx, lost.ID)
		require.That(t, err == nil && submit == lost, submit, err)
		after, err := idx.Operation(ctx, intent.OperationID)
		require.That(t, err == nil && after == before && slices.Equal(h.routes.pending, pending), after, err)
		row, err := idx.Operation(ctx, registered.ID)
		require.That(t, err == nil && row == registered && h.routes.sending == later && later.op == registered, "changed registered input", row, err)
	}
}
