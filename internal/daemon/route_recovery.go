package daemon

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

func (s *Server) recoverCreates(ctx context.Context) error {
	pending, err := s.index.PendingCreates(ctx)
	if err != nil {
		return err
	}
	// Recovery never allocates a writer, and discovery cannot supply a
	// missing create response. A saved turn may precede its stream and ACK.
	for _, i := range pending {
		if i.Received != nil {
			instance, _ := s.backends.Lookup(i.Instance)
			if store, ok := instance.Driver.(driver.DraftStore); ok {
				m, ready, err := store.InspectDraft(ctx, *i.Received, i.CWD)
				if err == nil && m.Key == *i.Received {
					if ready {
						_, err = s.index.CommitCreate(ctx, i.OperationID, i.Instance, m)
					} else {
						_, err = s.bindDraftTail(ctx, i.OperationID, i.Instance, m)
					}
					if err == nil {
						continue
					}
					if !errors.Is(err, catalog.ErrConflict) && !errors.Is(err, catalog.ErrOwnership) && !errors.Is(err, catalog.ErrUnresolved) {
						return err
					}
				}
			}
		}
		if err := s.index.MarkCreateUnknown(ctx, i.OperationID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) clientCreate(p *peer, id uint64, v proto.SessionNewParams) {
	if v.ProjectCwd != "" {
		v.ProjectCwd = filepath.Clean(s.expandCwd(v.ProjectCwd))
	}
	if v.Cwd != "" || v.ProjectCwd == "" {
		v.Cwd = filepath.Clean(s.expandCwd(v.Cwd))
	}
	var r proto.ModelRoute
	var result any
	var err error
	if v.ProjectCwd != "" && v.ProjectCwd != v.Cwd {
		err = s.checkSessionWorktree(p.ctx, v.ProjectCwd, v.Cwd)
	} else {
		v.Cwd, err = s.existingDirectory(v.Cwd)
	}
	if err == nil {
		r, err = s.findRoute(p.ctx, v.Cwd, v.RouteID, v.Thinking)
	}
	if err == nil {
		result, err = s.createRoute(p, v, r)
	}
	p.reply(id, result, routeError(err))
}

func (s *Server) acknowledge(p *peer, id string) (catalog.Operation, error) {
	ctx := p.ctx
	op, err := s.index.Operation(ctx, id)
	if err != nil {
		return op, err
	}
	// A concurrent cold open must either read the new pending set or receive
	// its change event after publishing the previous snapshot.
	release, err := s.reserveLogicalOpen(ctx, op.LogicalID)
	if err != nil {
		return catalog.Operation{}, err
	}
	defer release()

	// A concurrent acknowledgement may have won the reservation. A replay
	// is a read, not another queue change or reconciliation trigger.
	current, err := s.index.Operation(ctx, id)
	if err != nil || current.State == "acknowledged" {
		return current, err
	}
	if current.LogicalID != op.LogicalID || current.State == "registered" || current.State == "queued" {
		return catalog.Operation{}, catalog.ErrConflict
	}
	if h := s.recoveryHandle(op.LogicalID); h != nil {
		// Adoption and publication run on this actor. Keep the permission
		// check and the durable transition in the same job, even on disconnect.
		var ack catalog.Operation
		err, ok := askActor(context.Background(), h, func() error {
			if h.retired || h.logicalID != op.LogicalID || !s.isCurrentHandle(h, op.LogicalID) {
				return logicalUnavailable("binding_changed")
			}
			if c := h.creation; c != nil && c.creator != p {
				return logicalUnavailable("identity_pending")
			}
			var err error
			ack, err = s.index.AcknowledgeOperation(ctx, id)
			if err != nil {
				return err
			}
			h.routes.paused = h.routes.queue.len() > 0
			h.notifyOperation(ack)
			if ack.Kind == "submit" && h.creation != nil && h.phase == proto.PhaseCold {
				h.finishPrivateDraft()
			}
			h.reconcileIdleTail()
			h.publish()
			return nil
		})
		if !ok {
			return catalog.Operation{}, logicalUnavailable("writer_closed")
		}
		return ack, err
	}
	op, err = s.index.AcknowledgeOperation(ctx, id)
	if err != nil {
		return catalog.Operation{}, err
	}
	if op.Kind == "submit" {
		if i, err := s.index.DraftReceipt(ctx, op.LogicalID); err == nil && i.Received != nil {
			m := driver.Metadata{Key: *i.Received, CWD: i.CWD}
			if _, err := s.bindDraftTail(ctx, i.OperationID, i.Instance, m); err == nil {
				s.changed()
			}
		}
	}
	s.reconcileOpen(ctx, op.LogicalID, "", nil)
	return op, nil
}
