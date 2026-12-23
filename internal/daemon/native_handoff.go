package daemon

import (
	"cmp"
	"context"
	"errors"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/proto"
)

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

	s := h.s
	logicalID, cwd, projectCwd, file := h.logicalID, h.state.Cwd, h.projectCWD, h.file
	if projectCwd == cwd {
		projectCwd = ""
	}
	epoch, activity := r.epoch, r.activity
	h.goWithTimeout(s.ctx, startTimeout, func(ctx context.Context) {
		if err := s.ledger.CheckTail(ctx, logicalID); err != nil {
			p.reply(id, nil, routeError(err))
			return
		}
		if !s.visibleHandoffSource(ctx, logicalID, m) || s.blockedRouteWriter(m.Instance, m.Key) {
			p.reply(id, nil, logicalUnavailable(proto.HandoffUnverified))
			return
		}
		if file != "" {
			if _, _, err := s.verifyFileMember(ctx, file, logicalID, m.Key); err != nil {
				p.reply(id, nil, logicalUnavailable(proto.HandoffUnverified))
				return
			}
		}
		text, err := s.handoffDraftText(ctx, src, export, m.Key, w)
		if err != nil {
			p.reply(id, nil, err)
			return
		}
		if !h.post(func() {
			if h.retired || h.hidden || h.logicalID != logicalID || h.nativeRef != m || h.source != m.Instance ||
				h.routes.writer != w || (w != nil && w.Source().Epoch != epoch) || (w == nil && h.phase != proto.PhaseCold) ||
				h.routes.activity != activity || h.busy() || h.routeAdmissionBusy() || h.routes.settle != nil ||
				h.routes.ownerBlocked() || h.checkActionTarget(v.Target) != nil {
				p.reply(id, nil, logicalUnavailable(proto.HandoffUnverified))
				return
			}
			if _, err := s.backends.Writer(dst.ID); err != nil {
				p.reply(id, nil, logicalUnavailable(proto.HandoffTargetUnavailable))
				return
			}
			p.reply(id, proto.SessionHandoffResult{
				TargetBackend: dst.ID,
				Cwd:           cwd,
				ProjectCwd:    projectCwd,
				Text:          text,
			}, nil)
		}) {
			p.reply(id, nil, gone)
		}
	})
	return nil
}

func (s *Server) visibleHandoffSource(ctx context.Context, id string, want catalog.NativeRef) bool {
	sess, err := s.index.GetSession(ctx, id)
	return err == nil && !sess.Hidden && sess.Native.Present() && sess.Native == want && sess.Native.Availability == "available"
}

func (s *Server) handoffDraftText(ctx context.Context, src driver.Instance, export driver.PublicHistory, key driver.NativeKey, w *execution.Session) (string, error) {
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
