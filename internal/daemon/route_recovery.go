package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
)

func (s *Server) recoverCreates(ctx context.Context) error {
	pending, err := s.index.PendingCreates(ctx)
	if err != nil {
		return err
	}
	// The current intent format stores a reservation, not a durable native
	// response. Preserve ownership uncertainty; let unrelated directories
	// publish even if the crashed process never reported the allocated ID.
	for _, i := range pending {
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
	b, _ := json.Marshal([4]string{"session.new:v1", v.Cwd, v.RouteID, v.Thinking})
	return b
}

func (s *Server) clientCreate(p *peer, id uint64, v proto.SessionNewParams) {
	// Replay precedes mutable preconditions, including disk/model discovery.
	v.Cwd = filepath.Clean(s.expandCwd(v.Cwd))
	if replay, err := s.replayClientCreate(p, id, v); replay {
		if err != nil {
			p.reply(id, nil, routeError(err))
		}
		return
	}
	var r proto.ModelRoute
	var result any
	var err error
	if v.Cwd, err = s.gitDirectory(v.Cwd); err == nil {
		r, err = s.findRoute(p.ctx, v.Cwd, v.RouteID, v.Thinking)
	}
	if err == nil {
		result, err = s.newNative(p, v, r, "")
	}
	p.reply(id, result, routeError(err))
}

func (s *Server) newNative(p *peer, v proto.SessionNewParams, r proto.ModelRoute, first string) (proto.SessionOpened, error) {
	if i, _, ok := s.legacyInstance(); ok && i.ID == r.BackendID {
		v.Provider, v.ModelID = r.Provider, r.Model
		return s.createRoutedPi(p, v, first)
	}
	return s.createRoute(p, v, r, first)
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

func (s *Server) recoveryHandle(id string) *handle {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.byLogical[id]; h != nil {
		return h
	}
	// An unpublished live Pi draft is deliberately absent from byLogical.
	for _, h := range s.handles {
		if h.logicalID == id {
			return h
		}
	}
	return nil
}

// Call only after verifying a reconnect from the original device.
func (h *handle) adoptDraft(p *peer) {
	next := *h.creation
	next.creator = p
	h.s.mu.Lock()
	h.creation = &next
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
		return true, s.openLogical(p, req, d.Logical)
	}
	if d.Stage != "creating" {
		// The receipt remains queryable. There is no verified native handle to return.
		return true, logicalUnavailable(d.Stage)
	}
	h := s.recoveryHandle(d.ID)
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
		if c.op != v.CreationID || h.phase != proto.PhaseLive || h.client == nil {
			ready <- draftResult{err: logicalUnavailable("identity_pending")}
			return
		}
		if _, _, e := c.reader.CreatedMetadata(p.ctx, c.rel, h.state.ID, c.cwd, h.selected); e != nil {
			ready <- draftResult{err: logicalUnavailable("unverified_identity")}
			return
		}
		if c.creator.ctx.Err() != nil && c.creator.device == p.device {
			// Reconnect with the original request may adopt its still-live draft.
			// Never evict an active creator or write to the native process here.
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
			row, e := s.index.Get(p.ctx, d.ID)
			if e != nil {
				return true, e
			}
			return true, s.openLogical(p, req, row)
		case <-h.done:
			return true, logicalUnavailable("writer_closed")
		case <-p.ctx.Done():
			return true, p.ctx.Err()
		}
	}
	return true, logicalUnavailable("identity_pending")
}

func (s *Server) acknowledge(ctx context.Context, id string) (catalog.Operation, error) {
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
	op, err = s.index.AcknowledgeOperation(ctx, id)
	if err != nil {
		return catalog.Operation{}, err
	}
	if h := s.recoveryHandle(op.LogicalID); h != nil {
		h.post(func() {
			h.routes.paused = len(h.routes.queue) > 0
			h.notifyOperation(op)
			h.reconcilePiTail()
			h.publish()
		})
	} else if ms, e := s.index.Members(ctx, op.LogicalID); e == nil && len(ms) != 0 {
		s.reconcileOpen(ctx, op.LogicalID, "", nil)
	}
	return op, nil
}
