package daemon

import (
	"context"
	"crypto/rand"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
)

func (h *handle) segmented() bool {
	return h.timelineMembers != nil || h.routes.membership.Load() != nil
}
func (h *handle) usesController() bool { return h.logicalOnly || h.routes.membership.Load() != nil }
func (h *handle) canTransfer(j *routeInput) bool {
	a, ok := h.s.backends.Lookup(j.member.Instance)
	if !ok {
		return false
	}
	b, e := h.s.backends.Writer(j.route.BackendID)
	if e != nil {
		return false
	}
	_, export := a.Driver.(driver.HandoffExport)
	_, target := b.Driver.(driver.PrefixTarget)
	_, legacy := a.Driver.(ownedBranchReader)
	return export && target && (h.usesController() || legacy)
}
func transferInput(j *routeInput) driver.Input {
	in := driver.Input{Speed: j.v.Speed, OperationID: j.op.ID, Text: j.v.Text, Model: j.route.Model, Provider: j.route.Provider, Thinking: j.op.Thinking, Intent: j.v.Intent}
	for _, i := range j.v.Images {
		in.Images = append(in.Images, driver.Image{Data: i.Data, MIMEType: i.MimeType})
	}
	return in
}
func (h *handle) transferFailed(j *routeInput, reason string) {
	if h.routes.sending != j {
		return
	}
	h.routes.transition.Store(false)
	h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, reason)
}

type pathCreation interface {
	ReserveCreatePath(string) (string, error)
	CreatedLease(driver.NativeKey, string, string) (string, error)
}

// Both fresh drafts and new handoff targets must reserve a Pi path before
// opening the writer. Other backends allocate their own identities.
func reserveNativePath(i driver.Instance, cwd string) (string, error) {
	if i.Kind != "pi" {
		return "", nil
	}
	d, ok := i.Driver.(pathCreation)
	if !ok {
		return "", driver.ErrUnavailable
	}
	path, err := d.ReserveCreatePath(cwd)
	if path == "" && err == nil {
		return "", driver.ErrHistory
	}
	return path, err
}

func (s *Server) recordNativeLease(ctx context.Context, i driver.Instance, op, cwd, path string, key driver.NativeKey) error {
	if i.Kind != "pi" {
		return nil
	}
	d, ok := i.Driver.(pathCreation)
	if !ok || path == "" {
		return driver.ErrHistory
	}
	lease, err := d.CreatedLease(key, cwd, path)
	if err != nil {
		return err
	}
	return s.index.RecordCreateLease(ctx, op, path, lease)
}

type ownedBranchReader interface {
	ReadOwnedBranch(context.Context, *rpc.Client, driver.NativeKey, string, string) (driver.History, error)
}

func (h *handle) startTransfer(j *routeInput) {
	w, c := h.routes.writer, h.client
	if j.v.Intent != "next" || !h.canTransfer(j) || w != nil && w.Source().Key != j.member.Key || h.busy() || len(h.routes.turns) > 0 {
		h.transferFailed(j, "handoff_unavailable")
		return
	}
	inst, e := h.s.backends.Writer(j.route.BackendID)
	if e != nil {
		h.transferFailed(j, "route_unavailable")
		return
	}
	if e = h.s.index.CheckTail(h.s.ctx, h.logicalID); e != nil {
		h.transferFailed(j, "reconciliation_required")
		return
	}
	if w == nil && c == nil {
		if !h.usesController() {
			h.ensureLive(func(e error) {
				if e != nil {
					h.transferFailed(j, "source_unavailable")
				} else {
					h.startTransfer(j)
				}
			})
			return
		}
		h.restoreTransferSource(j)
		return
	}
	stamp, activity := h.settled, h.routes.activity
	h.routes.transition.Store(true)
	id, cwd, source, key, input := h.logicalID, h.state.Cwd, j.member.Instance, j.member.Key, transferInput(j)
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(h.s.ctx, startTimeout)
		defer cancel()
		var t nativeTransfer
		gs, e := h.s.index.Segments(ctx, id)
		if e == nil && (len(gs) == 0 || gs[len(gs)-1].Key != key) {
			e = driver.ErrHistory
		}
		var live driver.History
		idle := func() error {
			if w != nil {
				return checkWriterIdle(ctx, w)
			}
			ok, e := pirpc.ConfirmIdle(ctx, c)
			if !ok && e == nil {
				return driver.ErrBusy
			}
			return e
		}
		read := func(after string) (driver.History, error) {
			if w != nil {
				return w.ReadLiveHistory(ctx, after)
			}
			i, _ := h.s.backends.Lookup(source)
			return i.Driver.(ownedBranchReader).ReadOwnedBranch(ctx, c, key, cwd, after)
		}
		if e == nil {
			e = idle()
		}
		if e == nil {
			live, e = read(gs[len(gs)-1].After)
		}
		if e == nil {
			t, e = h.s.prepareTransfer(ctx, id, source, cwd, key, live, inst, input)
		}
		if e == nil {
			e = idle()
		}
		if e == nil {
			var check driver.History
			check, e = read(gs[len(gs)-1].After)
			if e == nil && (live.Through != check.Through || live.Fingerprint != check.Fingerprint) {
				e = driver.ErrHistory
			}
			if e == nil {
				e = idle()
			}
		}
		h.post(func() {
			if h.routes.sending != j {
				return
			}
			if e != nil || h.busy() || w != h.routes.writer || c != h.client || h.routes.activity != activity || h.routes.paused || c != nil && (!h.drainBeforeStop() || stamp != h.settled || h.barrierErr != nil) {
				reason := transferReason(e)
				h.transferFailed(j, reason)
				return
			}
			// A crash after attaching a fresh target but before BeginTransfer
			// must not hide the old history or make an unsealed disk tail
			// authoritative. Save this verified prefix while still owning
			// the source; do not close its segment or credit the target.
			if t.metadata != nil {
				if err := h.s.index.CheckpointMetadata(h.s.ctx, t.ledger.Source, *t.metadata); err != nil {
					h.transferFailed(j, "source_unverified")
					return
				}
				t.ledger.Source.Tail = t.ledger.SourceTail
			} else if t.resume == nil && (t.ledger.Source.Tail != t.ledger.SourceTail || t.ledger.Source.SeqEnd != t.ledger.SourceEnd) {
				if err := h.s.index.Checkpoint(h.s.ctx, t.ledger.Source, t.ledger.SourceTail, t.ledger.SourceEnd); err != nil {
					h.transferFailed(j, "source_unverified")
					return
				}
				t.ledger.Source.Tail, t.ledger.Source.SeqEnd = t.ledger.SourceTail, t.ledger.SourceEnd
			}
			h.releaseTransfer(w, c, source, func(err error) {
				if err != nil {
					h.transferFailed(j, "cleanup_pending")
					return
				}
				if h.routes.sending != j {
					return
				}
				h.routes.epoch++
				h.acquireTransfer(j, t, cwd, h.routes.epoch)
			})
		})
	})
}
func transferReason(err error) string {
	if errors.Is(err, handoff.ErrBudget) {
		return "handoff_budget"
	}
	for _, r := range []handoff.Reason{handoff.UnsafeCredentials, handoff.UnsafeText, "source_tail_unverified", "handoff_model_unconfirmed", "handoff_model_window_unconfirmed", "handoff_model_text_input_unconfirmed", "handoff_image_readback_unsupported"} {
		if errors.Is(err, r) {
			return string(r)
		}
	}
	return "handoff_unverified"
}
func checkWriterIdle(ctx context.Context, w *execution.Session) error {
	ok, e := w.ConfirmIdle(ctx)
	if e == nil && !ok {
		return driver.ErrBusy
	}
	return e
}

// Pi initializes model/thinking settings before the first prompt. Use the
// authenticated boundary before those entries, including for a previously
// claimed candidate that never obtained a send permit.
func targetStart(kind string, expected catalog.Boundary, live driver.History) catalog.Boundary {
	if kind == "pi" && live.Settings.Last != "" {
		if expected.Cursor == "" && expected.Fingerprint == "" {
			expected.Fingerprint = live.Settings.BaseFingerprint
		}
		if live.AtStart(expected.Cursor, expected.Fingerprint) {
			return expected
		}
	}
	return catalog.Boundary{Cursor: live.Through, Fingerprint: live.Fingerprint, Branch: expected.Branch}
}

func (h *handle) acquireTransfer(j *routeInput, t nativeTransfer, cwd string, epoch uint64) {
	route, thinking, hasImages := j.op.Route, j.op.Thinking, len(j.v.Images) > 0
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(h.s.ctx, startTimeout)
		defer cancel()
		var e error
		var w *execution.Session
		var create, path string
		inst := t.target
		var members []catalog.Member
		var committed bool
		var rebuild bool
		original := t.input
		if t.resume == nil {
			if h.s.blockedRouteWriter(inst.ID, driver.NativeKey{}) {
				e = driver.ErrBusy
			}
			ns := ""
			switch d := inst.Driver.(type) {
			case interface{ DiscoveryNamespace() string }:
				ns = d.DiscoveryNamespace()
			case interface{ RouteScope() string }:
				ns = d.RouteScope()
			}
			if e == nil {
				path, e = reserveNativePath(inst, cwd)
			}
			if e == nil {
				create = rand.Text()
				var v catalog.CreateDecision
				v, e = h.s.ledger.BeginCreate(ctx, catalog.Intent{OperationID: create, LogicalID: t.ledger.Source.LogicalID, Instance: inst.ID, Kind: inst.Kind, CWD: cwd, Namespace: ns, ReservedPath: path})
				if e == nil && !v.Dispatch {
					e = catalog.ErrConflict
				}
			}
		} else if h.s.blockedRouteWriter(inst.ID, *t.resume) {
			e = driver.ErrBusy
		}
		if e == nil {
			w, e = h.routes.controller.Open(ctx, h.s.backends, inst.ID, driver.OpenRequest{CWD: cwd, Resume: t.resume, Epoch: epoch, CreatePath: path})
			if create != "" {
				if e != nil {
					h.s.recordFailedOpen(create, w, e)
				} else {
					e = h.s.recordNativeLease(ctx, inst, create, cwd, path, w.Source().Key)
					if e == nil {
						_, e = h.s.ledger.CommitCreate(ctx, create, inst.ID, driver.Metadata{Key: w.Source().Key, CWD: cwd})
						committed = e == nil
					}
					if e != nil {
						_ = h.s.index.MarkCreateUnknown(h.s.ctx, create)
					}
				}
			}
		}
		if e == nil {
			e = checkWriterIdle(ctx, w)
		}
		if e == nil {
			var anchor driver.History
			anchor, e = w.ReadLiveHistory(ctx, t.anchor.Cursor)
			start := targetStart(inst.Kind, t.anchor, anchor)
			if e == nil && t.resume != nil && t.fresh != nil && start.Cursor != "" && t.anchor.Cursor != "" && start.Cursor != t.anchor.Cursor {
				// Only a proven descendant past the old fixed tail authorizes a
				// fresh target. A different/missing ancestor, lock failure or
				// unknown receipt never enters this fallback.
				prior, re := inst.Driver.ReadHistory(ctx, *t.resume, driver.Span{Through: t.anchor.Cursor, Fingerprint: t.anchor.Fingerprint})
				suffix, se := w.ReadLiveHistory(ctx, t.anchor.Cursor)
				rebuild = re == nil && se == nil && prior.Fingerprint == t.anchor.Fingerprint && suffix.Through == start.Cursor && suffix.Fingerprint == start.Fingerprint && checkWriterIdle(ctx, w) == nil
			}
			if e == nil && (t.anchor.Cursor == "" && (start.Cursor != "" || len(anchor.Records) > 0) || t.resume != nil && t.anchor.Fingerprint != "" && start != t.anchor) {
				e = driver.ErrHistory
			}
			if e == nil {
				e = t.compose(h.s, w.Source().Key, start)
				if d, ok := inst.Driver.(interface {
					CheckTransferCapacity(context.Context, driver.NativeKey, string, driver.Input) error
				}); e == nil && t.resume != nil && ok {
					e = d.CheckTransferCapacity(ctx, w.Source().Key, cwd, t.input)
					rebuild = errors.Is(e, handoff.ErrBudget) && t.fresh != nil && t.anchor.Cursor != ""
				}
			}
		}
		var rs []proto.ModelRoute
		if e == nil {
			rs, e = h.s.liveRouteCatalog(ctx, cwd, inst.ID, w)
			r, err := findInRoutes(rs, route, thinking)
			if e == nil && (err != nil || r.BackendID != inst.ID || hasImages && !r.Images) {
				e = driver.ErrUnavailable
			}
		}
		if e == nil {
			members, e = h.s.index.Members(ctx, t.ledger.Source.LogicalID)
			if e == nil {
				e = t.recheck(ctx, h.s, members)
			}
		}
		if e != nil && committed && len(members) == 0 {
			members, _ = h.s.index.Members(ctx, t.ledger.Source.LogicalID)
		}
		if !h.post(func() {
			if committed && h.routes.sending == j && len(members) > 0 {
				h.rememberTransferMembers(j, members)
			}
			// Only this acquisition has the creation lease. Once it closes an
			// unpersisted header cannot be authenticated by a later Resume.
			release := func(done func(error)) {
				if committed && path != "" {
					h.releaseTransferWith(w, nil, func() error { return h.closeClaimedPi(w, inst, create, t.ledger.Source.LogicalID, cwd, path) }, done)
					return
				}
				h.releaseTransfer(w, nil, inst.ID, done)
			}
			if e != nil || h.routes.sending != j {
				release(func(ce error) {
					if ce != nil {
						h.transferFailed(j, "cleanup_pending")
						return
					}
					if rebuild && h.routes.sending == j && !h.routes.paused {
						t.input = original
						t.resume = nil
						t.anchor = catalog.Boundary{}
						t.prefix = *t.fresh
						t.fresh = nil
						t.setRanges(t.prefix)
						h.routes.epoch++
						h.acquireTransfer(j, t, cwd, h.routes.epoch)
						return
					}
					reason := transferReason(e)
					if reason == "handoff_unverified" {
						reason = "target_unverified"
					}
					h.transferFailed(j, reason)
				})
				return
			}
			if err := h.s.ledger.BeginTransfer(h.s.ctx, t.ledger); err != nil {
				release(func(ce error) {
					if ce != nil {
						h.transferFailed(j, "cleanup_pending")
						return
					}
					h.transferFailed(j, "dispatch_fenced")
				})
				return
			}
			h.routes.writer = w
			// Already authenticated under this writer. Admission during the
			// outstanding prompt must not queue a model RPC behind its ACK.
			h.rememberModelDirectory(inst.ID, rs)
			h.rememberTransferMembers(j, members)
			h.routes.writerInstance = inst.ID
			h.routes.tail = ""
			h.phase = proto.PhaseLive
			j.op.State = "send_attempting"
			j.admitted = make(chan struct{})
			h.notifyOperation(j.op)
			h.watchRoute(w)
			h.publish()
			h.deliverTransfer(j, t, w)
		}) && w != nil {
			if committed && path != "" {
				h.closeClaimedPi(w, inst, create, t.ledger.Source.LogicalID, cwd, path)
			} else {
				h.releaseRouteInstance(w, inst.ID)
			}
		}
	})
}
func (h *handle) deliverTransfer(j *routeInput, t nativeTransfer, w *execution.Session) {
	ready := j.admitted
	id := t.ledger.OperationID
	h.ops.Go(func() {
		sendCtx, stop := context.WithTimeout(h.s.ctx, 2*time.Minute)
		r, sendErr := w.SendAdmitted(sendCtx, t.input, ready)
		stop()
		// The transport deadline isn't the deadline to record its outcome.
		// Server.Close joins this actor before closing the private index.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(h.s.ctx), 5*time.Second)
		defer cancel()
		var e error
		verified := false
		receipt := r.AckID
		if receipt == "" {
			receipt = r.TurnID
		}
		handled := t.target.Kind == "pi" && pi.PromptHandled(r)
		negative := r.State == driver.Rejected || r.State == driver.NotWritten
		reason := "target_receipt_missing"
		if r.State == driver.NotWritten {
			if why := transferReason(sendErr); why != "handoff_unverified" {
				reason = why
			}
		}
		if d, ok := t.target.Driver.(interface {
			UnpersistedCandidate(context.Context, driver.NativeKey, string) bool
		}); (handled || negative) && ok && t.ledger.TargetStart.Cursor == "" && d.UnpersistedCandidate(ctx, t.ledger.Target, t.ledger.TargetStart.Fingerprint) {
			if handled {
				reason = ""
			} else {
				receipt = ""
			}
			e = h.s.index.EndEmptyPiTransfer(ctx, id, t.ledger.Target, receipt, reason)
		} else if handled {
			e = h.s.index.HandleTransfer(ctx, id, t.ledger.Target, receipt)
		} else if r.State != driver.Accepted || receipt == "" {
			e = h.s.index.FailTransfer(ctx, id, negative, reason)
		} else {
			e = h.s.ledger.CommitHandoff(ctx, id, t.ledger.Target, receipt, r.MessageID)
			if e == nil {
				verified = h.s.verifyPrefix(ctx, t.target.Driver.(driver.PrefixTarget), t.ledger, receipt, r)
			}
		}
		if e != nil {
			_ = h.s.index.FailTransfer(ctx, id, false, "receipt_not_committed")
		}
		op, err := h.s.index.Operation(ctx, id)
		h.post(func() {
			if h.routes.sending != j || h.routes.writer != w {
				if current, re := h.s.index.Operation(h.s.ctx, id); re == nil {
					h.notifyOperation(current)
					h.publish()
				}
				return
			}
			if err == nil && (op.State == "failed" || handled && op.State == "completed") {
				// No model turn, no prefix coverage. Keep the original member
				// current until another operation completes the switch.
				h.releaseTransfer(w, nil, t.target.ID, func(ce error) {
					if h.routes.sending != j {
						return
					}
					clear(h.routes.earlyEnd)
					h.routes.sending = nil
					h.routes.transition.Store(false)
					h.source, h.state.ID = j.member.Instance, j.member.Key.ID
					h.routes.paused = h.routes.paused || !handled || ce != nil
					j.op = op
					h.notifyOperation(op)
					if j.reply != nil {
						j.reply(statusOf(op), ce)
						j.reply = nil
					}
					h.reloadTransferTimeline()
					h.publish()
					if handled && ce == nil {
						h.pumpRoute()
					}
				})
				return
			}
			h.routes.sending = nil
			h.routes.transition.Store(false)
			h.routes.paused = h.routes.paused || !verified || e != nil || err != nil
			if err == nil {
				j.op = op
				h.notifyOperation(op)
				if op.State == "accepted" {
					if !verified {
						h.routes.unverifiedTurn = op.ID
					}
					h.source = t.target.ID
					h.state.ID = w.Source().Key.ID
					h.state.Thinking = op.Thinking
					h.routes.active, h.routes.activeThinking = op.Route, op.Thinking
					if h.routes.turns == nil {
						h.routes.turns = map[string][]catalog.Operation{}
					}
					h.routes.turns[r.TurnID] = append(h.routes.turns[r.TurnID], op)
					h.beginRouteWork(r.TurnID)
				}
			}
			if j.reply != nil {
				j.reply(statusOf(j.op), errors.Join(e, err))
				j.reply = nil
			}
			h.reloadTransferTimeline()
			if ok, seen := h.routes.earlyEnd[r.TurnID]; seen {
				delete(h.routes.earlyEnd, r.TurnID)
				h.settleRouteTurn(w, r.TurnID, ok)
			}
			h.publish()
		})
	})
}
func (h *handle) reloadTransferTimeline() {
	if h.routes.transition.Load() {
		return
	}
	id := h.logicalID
	w := h.routes.writer
	if h.routes.timelineLoading {
		h.routes.timelineAgain = true
		return
	}
	h.routes.timelineLoading = true
	cache, version, epoch := h.routes.prefix, h.routes.timelineVersion, h.routes.epoch
	wait := h.routes.checkHistoryFor
	h.routes.checkHistoryFor = nil
	if wait != nil && cache != nil && hasHistoryGap(cache.items) {
		cache = nil // a cached missing sealed span is not independent evidence
	}
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(h.s.ctx, startTimeout)
		defer cancel()
		ms, e := h.s.index.Members(ctx, id)
		var proj timelineProjection
		var plan timelineEvidence
		if e == nil {
			plan, e = h.s.timelineEvidence(ctx, id)
		}
		if e == nil && len(plan.segments) > 0 {
			proj, e = h.s.loadTimelineUsing(ctx, id, ms, plan, cache)
		}
		h.post(func() {
			h.routes.timelineLoading = false
			again := h.routes.timelineAgain
			h.routes.timelineAgain = false
			if again {
				defer h.reloadTransferTimeline()
			}
			current := e == nil && len(plan.segments) > 0 && version == h.routes.timelineVersion && epoch == h.routes.epoch && w == h.routes.writer && !h.routes.transition.Load() && h.sameColdMember(ms)
			if current {
				h.installTimeline(proj)
				h.publish()
			}
			if wait != nil && h.routes.sending == wait {
				if h.routes.paused {
					h.finishRoute(wait, driver.Receipt{State: driver.NotWritten}, "dispatch_paused")
					return
				}
				if !current || h.routes.historyGap || proj.activeKey != plan.segments[len(plan.segments)-1].Key {
					h.finishRoute(wait, driver.Receipt{State: driver.NotWritten}, "history_unavailable")
					return
				}
				// Still before send_attempting: repeat normal ownership and route
				// admission, not registration or a previous native dispatch.
				h.sendRoute(wait)
			}
		})
	})
}
