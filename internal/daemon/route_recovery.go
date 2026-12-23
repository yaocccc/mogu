package daemon

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"time"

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

// The wire request is normalized before model discovery or allocation. The
// selected route after creation, expanded provider/model and native path are
// deliberately not part of the original client request.
func clientCreateRequest(v proto.SessionNewParams) []byte {
	fields := []string{"session.new:v1", v.Cwd, v.RouteID, v.Thinking}
	if v.ProjectCwd != "" {
		fields = append(fields, v.ProjectCwd)
	}
	return marshal(fields)
}

func (s *Server) clientCreate(p *peer, id uint64, v proto.SessionNewParams) {
	// Replay precedes mutable preconditions, including disk/model discovery.
	if v.ProjectCwd != "" {
		v.ProjectCwd = filepath.Clean(s.expandCwd(v.ProjectCwd))
	}
	if v.Cwd != "" || v.ProjectCwd == "" {
		v.Cwd = filepath.Clean(s.expandCwd(v.Cwd))
	}
	if replay, err := s.replayClientCreate(p, id, v); replay {
		if err != nil {
			p.reply(id, nil, routeError(err))
		}
		return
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
		result, err = s.createRoute(p, v, r, "")
	}
	p.reply(id, result, routeError(err))
}

// Call before replying. The posted job precedes any subscribe from the client,
// so its first snapshot cannot carry evidence read while the result was pending.
func (h *handle) recordCreateResult(v proto.SessionNewParams, cause error) error {
	// The client may have lost its connection just before the actual result.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(h.s.ctx), 2*time.Second)
	defer cancel()
	err := h.s.index.FinishClientCreate(ctx, v.CreationID, clientCreateRequest(v), cause == nil)
	if cause != nil || err != nil {
		return errors.Join(logicalUnavailable("creation_unconfirmed"), cause, err)
	}
	h.post(func() { h.invalidateDelivery(); h.publish() })
	return nil
}

// openPendingDraft handles session.open for a logical session whose native
// reference has not been committed yet. Only a handoff draft's creator (or a
// reconnected peer on the same device) may follow the live reservation.
func (s *Server) openPendingDraft(p *peer, request uint64, id string) error {
	if h := s.recoveryHandle(id); h != nil && h.post(func() {
		if c := h.creation; c != nil && !c.handoff {
			p.reply(request, nil, logicalUnavailable("identity_pending"))
			return
		} else if c != nil && c.creator != p {
			if !c.canAdopt(p) {
				p.reply(request, nil, logicalUnavailable("identity_pending"))
				return
			}
			h.adoptDraft(p)
		}
		h.touch()
		p.reply(request, proto.SessionOpened{Session: h.snapshot.Meta.SessionInfo}, nil)
	}) {
		return nil
	}
	return logicalUnavailable("identity_pending")
}

// Call only after verifying a reconnect from the original device.
func (h *handle) adoptDraft(p *peer) {
	next := *h.creation
	next.creator = p
	h.s.mu.Lock()
	h.creation = &next
	h.s.broadcastLiveLocked()
	h.s.mu.Unlock()
	if _, subscribed := h.subs[p]; subscribed {
		// The shared metadata hasn't changed, but this subscriber's view has.
		// Advance the same revision for every subscriber, as in publish.
		h.snapshot.Revision++
		h.emitPatch(proto.Patch{Session: h.id, Revision: h.snapshot.Revision, Meta: &h.snapshot.Meta})
	}
}

func (s *Server) replayClientCreate(p *peer, req uint64, v proto.SessionNewParams) (bool, error) {
	d, err := s.index.LookupClientCreate(p.ctx, v.CreationID, clientCreateRequest(v))
	if err != nil {
		return !errors.Is(err, sql.ErrNoRows), err
	}
	if d.ClientResult != "opened" {
		return true, logicalUnavailable("creation_unconfirmed")
	}
	if d.Stage == "bound" {
		return true, s.openLogical(p, req, d.ID)
	}
	h := s.recoveryHandle(d.ID)
	if d.Stage != "creating" && (d.Stage != "create_unknown" || h == nil) {
		// A durable receipt without a verified actor isn't an open handle.
		return true, logicalUnavailable(d.Stage)
	}
	type draftResult struct {
		info      proto.SessionInfo
		err       error
		published bool
	}
	ready := make(chan draftResult, 1)
	if h != nil && h.post(func() {
		c := h.creation
		if c == nil {
			// The disk header and turn arrived between our lookup and this job.
			ready <- draftResult{published: true}
			return
		}
		if c.op != v.CreationID || h.routes.writeFenced() || h.retired {
			ready <- draftResult{err: logicalUnavailable("identity_pending")}
			return
		}
		canAdopt := c.canAdopt(p)
		switch {
		case d.Stage == "creating" && h.phase == proto.PhaseLive:
			if _, e := h.draftMetadata(p.ctx); e != nil {
				ready <- draftResult{err: logicalUnavailable("unverified_identity")}
				return
			}
		case d.Stage != "create_unknown" || (p != c.creator && !canAdopt) || !h.canReclaimStoppedDraft(p.ctx):
			ready <- draftResult{err: logicalUnavailable("identity_pending")}
			return
		}
		if canAdopt {
			h.adoptDraft(p)
		}
		h.touch()
		ready <- draftResult{info: h.subscriptionMeta(p).SessionInfo}
	}) {
		select {
		case r := <-ready:
			if r.err != nil {
				return true, r.err
			}
			if !r.published {
				p.reply(req, proto.SessionOpened{Session: r.info}, nil)
				return true, nil
			}
			return true, s.openLogical(p, req, d.ID)
		case <-h.done:
			return true, logicalUnavailable("writer_closed")
		case <-p.ctx.Done():
			return true, p.ctx.Err()
		}
	}
	return true, logicalUnavailable("identity_pending")
}

// Reclaim only the right to address the pending receipt. This never opens
// a writer or promotes a create; acknowledgement must prove the tail anew.
func (h *handle) canReclaimStoppedDraft(ctx context.Context) bool {
	c, r := h.creation, &h.routes
	if h.phase != proto.PhaseCold || r.writer != nil || r.hasDebt() || r.mutating() ||
		!r.unresolved() || c.handoff || c.store == nil || c.key.ID == "" {
		return false
	}
	i, err := h.s.index.DraftReceipt(ctx, h.logicalID)
	if err != nil || i.OperationID != c.op || i.Received == nil || *i.Received != c.key {
		return false
	}
	m, _, err := c.store.InspectDraft(ctx, c.key, c.cwd)
	return err == nil && m.Key == c.key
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
	// Unsent operations can still move to a different actor via Redirect.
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
			if c := h.creation; c != nil && !c.handoff && c.creator != p {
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
