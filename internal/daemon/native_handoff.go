package daemon

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/proto"
)

type handoffWaiter struct {
	peer          *peer
	id            uint64
	targetBackend string
	target        *proto.ActionTarget
	gone          error
	stopWatch     func() bool
}

// handoffFlight deduplicates concurrent read-only handoff preparations on one
// session snapshot and ties cancellation to requester and handle lifetimes.
type handoffFlight struct {
	logicalID, cwd, projectCwd string
	member                     catalog.NativeRef
	writer                     *execution.Session
	epoch, activity            uint64
	cancel                     context.CancelFunc
	waiters                    []*handoffWaiter
}

func (f *handoffFlight) matches(logicalID, cwd string, m catalog.NativeRef, w *execution.Session, epoch, activity uint64) bool {
	return f.logicalID == logicalID && f.cwd == cwd && f.member == m && f.writer == w && f.epoch == epoch && f.activity == activity
}

func (h *handle) addHandoffWaiter(flight *handoffFlight, p *peer, id uint64, targetBackend string, target *proto.ActionTarget, gone error) {
	waiter := &handoffWaiter{
		peer:          p,
		id:            id,
		targetBackend: targetBackend,
		target:        target,
		gone:          gone,
	}
	waiter.stopWatch = context.AfterFunc(p.ctx, func() {
		h.post(func() { h.dropHandoffWaiter(flight, waiter) })
	})
	flight.waiters = append(flight.waiters, waiter)
}

func (h *handle) dropHandoffWaiter(flight *handoffFlight, waiter *handoffWaiter) {
	if h.routes.handoff != flight {
		return
	}
	idx := slices.Index(flight.waiters, waiter)
	if idx < 0 {
		return
	}
	flight.waiters = slices.Delete(flight.waiters, idx, idx+1)
	if len(flight.waiters) == 0 {
		h.routes.handoff = nil
		flight.cancel()
	}
}

func (h *handle) cancelHandoff(err error) {
	flight := h.routes.handoff
	if flight == nil {
		return
	}
	h.routes.handoff = nil
	flight.cancel()
	for _, waiter := range flight.waiters {
		if waiter.stopWatch != nil {
			waiter.stopWatch()
		}
		replyErr := err
		if replyErr == nil {
			replyErr = waiter.gone
		}
		waiter.peer.reply(waiter.id, nil, replyErr)
	}
	flight.waiters = nil
}

func (h *handle) finishHandoff(flight *handoffFlight, text string, err error) {
	if h.routes.handoff != flight {
		return
	}
	h.routes.handoff = nil
	waiters := flight.waiters
	flight.waiters = nil
	for _, waiter := range waiters {
		if waiter.stopWatch != nil {
			waiter.stopWatch()
		}
	}
	stale := h.retired || h.hidden || h.logicalID != flight.logicalID || h.nativeRef != flight.member ||
		h.source != flight.member.Instance || h.state.Cwd != flight.cwd ||
		h.routes.writer != flight.writer || (flight.writer != nil && flight.writer.Source().Epoch != flight.epoch) ||
		(flight.writer == nil && h.phase != proto.PhaseCold) ||
		h.routes.activity != flight.activity || h.busy() || h.routeAdmissionBusy() || h.routes.settle != nil ||
		h.routes.ownerBlocked()
	for _, waiter := range waiters {
		if err != nil {
			waiter.peer.reply(waiter.id, nil, err)
			continue
		}
		if stale || h.checkActionTarget(waiter.target) != nil {
			waiter.peer.reply(waiter.id, nil, logicalUnavailable(proto.HandoffUnverified))
			continue
		}
		if _, wErr := h.s.backends.Writer(waiter.targetBackend); wErr != nil {
			waiter.peer.reply(waiter.id, nil, logicalUnavailable(proto.HandoffTargetUnavailable))
			continue
		}
		waiter.peer.reply(waiter.id, proto.SessionHandoffResult{
			TargetBackend: waiter.targetBackend,
			Cwd:           flight.cwd,
			ProjectCwd:    flight.projectCwd,
			Text:          text,
		}, nil)
	}
}

func (h *handle) canHandoffSource() bool {
	source := h.ownerInstance()
	if source == "" || h.s.backends == nil {
		return false
	}
	src, ok := h.s.backends.Lookup(source)
	if !ok || src.Driver == nil {
		return false
	}
	if _, ok := src.Driver.(driver.PublicHistory); !ok {
		return false
	}
	for _, inst := range h.s.backends.Instances() {
		if inst.ID != source && inst.Driver != nil && inst.Health == driver.Ready {
			return true
		}
	}
	return false
}

func handoffReason(err error) string {
	switch {
	case errors.Is(err, driver.ErrBusy):
		return proto.HandoffBusy
	case errors.Is(err, handoff.ErrBudget):
		return proto.HandoffBudget
	case errors.Is(err, handoff.UnsafeCredentials):
		return proto.HandoffCredentialMaterial
	case errors.Is(err, handoff.UnsafeText):
		return proto.HandoffUnextractableText
	default:
		return proto.HandoffUnverified
	}
}

func (s *Server) handoffSession(p *peer, f proto.Frame) {
	v, ok := requestParams[proto.SessionHandoffParams](p, f)
	if !ok {
		return
	}
	if v.Session == "" || v.TargetBackend == "" {
		p.reply(f.ID, nil, problem(proto.CodeBadRequest, "session and targetBackend are required"))
		return
	}
	h := s.lookupHandle(v.Session)
	if h != nil {
		if err := s.handleAccess(p, h, f.Method); err != nil {
			p.reply(f.ID, nil, err)
			return
		}
	}
	gone := problem(proto.CodeNotFound, "unknown session")
	if h == nil || !h.deliver(p, f.ID, len(f.Params), gone, func() {
		if err := h.checkActionTarget(v.Target); err != nil {
			p.reply(f.ID, nil, err)
			return
		}
		if err := h.handoffRoute(p, f.ID, v, gone); err != nil {
			p.reply(f.ID, nil, err)
		}
	}) {
		p.reply(f.ID, nil, gone)
	}
}

// handoffRoute prepares a read-only sanitized Markdown draft for a new
// independent client tab. It never starts a destination writer, sends a prompt,
// migrates queued inputs, or modifies the source session.
func (h *handle) handoffRoute(p *peer, id uint64, v proto.SessionHandoffParams, gone error) error {
	r, m := &h.routes, h.nativeRef
	switch {
	case h.hidden || h.logicalID == "":
		return logicalUnavailable("logical_session_required")
	case h.creation != nil:
		return logicalUnavailable("identity_pending")
	case r.unresolved() || r.hasDebt():
		return logicalUnavailable("reconciliation_required")
	case r.writeFenced() || r.mutating():
		return logicalUnavailable(proto.HandoffUnverified)
	case h.busy() || h.routeAdmissionBusy() || r.settle != nil:
		return logicalUnavailable(proto.HandoffBusy)
	case !validExecutionCWD(h.state.Cwd):
		return logicalUnavailable("unlocated_cwd")
	case !m.Present() || h.state.ID != m.Key.ID || h.source != m.Instance || h.availability != "available" || m.Availability != "available":
		return logicalUnavailable(proto.HandoffUnverified)
	}
	src, ok := h.s.backends.Lookup(m.Instance)
	if !ok || src.Driver == nil {
		return logicalUnavailable(proto.HandoffUnverified)
	}
	export, ok := src.Driver.(driver.PublicHistory)
	if !ok {
		return logicalUnavailable(proto.HandoffUnsupported)
	}
	if v.TargetBackend == m.Instance {
		return problem(proto.CodeBadRequest, "target backend must differ from the current session backend")
	}
	dst, err := h.s.backends.Writer(v.TargetBackend)
	if err != nil {
		return logicalUnavailable(proto.HandoffTargetUnavailable)
	}
	if h.s.blockedRouteWriter(m.Instance, m.Key) {
		return logicalUnavailable(proto.HandoffUnverified)
	}
	w := r.writer
	if w != nil {
		if h.phase != proto.PhaseLive || !h.writerMatchesRef(m) {
			return logicalUnavailable(proto.HandoffUnverified)
		}
	} else if h.phase != proto.PhaseCold {
		return logicalUnavailable(proto.HandoffUnverified)
	}

	if p.ctx.Err() != nil {
		return p.ctx.Err()
	}
	s := h.s
	logicalID, cwd, projectCwd, file := h.logicalID, h.state.Cwd, h.projectCWD, h.file
	if projectCwd == cwd {
		projectCwd = ""
	}
	epoch, activity := r.epoch, r.activity
	if flight := r.handoff; flight != nil {
		if !flight.matches(logicalID, cwd, m, w, epoch, activity) {
			return logicalUnavailable(proto.HandoffBusy)
		}
		h.addHandoffWaiter(flight, p, id, dst.ID, v.Target, gone)
		return nil
	}
	ctx, cancel := context.WithTimeout(s.ctx, startTimeout)
	flight := &handoffFlight{
		logicalID:  logicalID,
		cwd:        cwd,
		projectCwd: projectCwd,
		member:     m,
		writer:     w,
		epoch:      epoch,
		activity:   activity,
		cancel:     cancel,
	}
	h.addHandoffWaiter(flight, p, id, dst.ID, v.Target, gone)
	r.handoff = flight
	h.ops.Go(func() {
		defer cancel()
		var text string
		var err error
		acquired := true
		if slots := s.handoffSlots; slots != nil {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				acquired = false
				err = logicalUnavailable(proto.HandoffUnverified)
			}
		}
		if acquired {
			text, err = s.prepareHandoffDraft(ctx, logicalID, cwd, file, m, src, export, w)
		}
		h.post(func() { h.finishHandoff(flight, text, err) })
	})
	return nil
}

func (s *Server) prepareHandoffDraft(ctx context.Context, logicalID, cwd, file string, m catalog.NativeRef, src driver.Instance, export driver.PublicHistory, w *execution.Session) (string, error) {
	if err := s.ledger.CheckTail(ctx, logicalID); err != nil {
		return "", routeError(err)
	}
	if !s.visibleHandoffSource(ctx, logicalID, m, cwd) || s.blockedRouteWriter(m.Instance, m.Key) {
		return "", logicalUnavailable(proto.HandoffUnverified)
	}
	if file != "" {
		if _, _, err := s.verifyFileMember(ctx, file, logicalID, m.Key); err != nil {
			if pe, ok := errors.AsType[*proto.Error](err); ok && pe.Reason == "cwd_changed" {
				return "", err
			}
			return "", logicalUnavailable(proto.HandoffUnverified)
		}
	}
	return s.handoffDraftText(ctx, src, export, m.Key, cwd, w)
}

func (s *Server) visibleHandoffSource(ctx context.Context, id string, want catalog.NativeRef, wantCWD string) bool {
	sess, err := s.index.GetSession(ctx, id)
	return err == nil && !sess.Hidden && sess.CWD == wantCWD && sess.Native.Present() && sess.Native == want && sess.Native.Availability == "available"
}

func handoffCWDMatches(raw, want string) bool {
	if !driver.ValidMetadataCWD(raw) || !filepath.IsAbs(raw) {
		return false
	}
	return filepath.Clean(raw) == filepath.Clean(want)
}

func (s *Server) handoffDraftText(ctx context.Context, src driver.Instance, export driver.PublicHistory, key driver.NativeKey, cwd string, w *execution.Session) (string, error) {
	var hist driver.History
	var err error
	if w != nil {
		if err = checkWriterIdle(ctx, w); err == nil {
			hist, err = w.ReadLiveHistory(ctx, "")
		}
	} else {
		// A cold handoff is a read. Never start or resume the source writer.
		if prover, ok := src.Driver.(driver.IdleProver); ok {
			proof, e := prover.AcquireIdle(ctx, key)
			if e != nil || proof == nil {
				return "", logicalUnavailable(handoffReason(cmp.Or(e, driver.ErrBusy)))
			}
			hist, err = src.Driver.ReadHistory(ctx, key, driver.Span{})
			if err == nil {
				err = proof.Check()
			}
			if closeErr := proof.Close(); err == nil {
				err = closeErr
			}
		} else {
			hist, err = src.Driver.ReadHistory(ctx, key, driver.Span{})
		}
	}
	if err != nil {
		return "", logicalUnavailable(handoffReason(err))
	}
	if !handoffCWDMatches(hist.CWD, cwd) {
		return "", logicalUnavailable("cwd_changed")
	}
	var records []handoff.Record
	for _, r := range hist.Records {
		if (r.Role != "user" && r.Role != "assistant") || strings.TrimSpace(r.Text) == "" {
			continue
		}
		if export.PublicRecord(key, r) {
			records = append(records, handoff.Record{
				Role: r.Role, Text: r.Text, PublicText: true, Required: r.Role == "user",
			})
		}
	}
	if len(records) == 0 {
		return "", logicalUnavailable(proto.HandoffEmpty)
	}
	budget := min(s.settings.Load().handoffLimit, ((16<<20)-4096)/6)
	text, err := handoff.Markdown(records, "", budget)
	if err != nil {
		return "", logicalUnavailable(handoffReason(err))
	}
	return text, nil
}
