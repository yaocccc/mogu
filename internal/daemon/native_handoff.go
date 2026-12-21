package daemon

import (
	"context"
	"crypto/rand"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/proto"
)

// The destination receives Markdown as ordinary first input in a new session.
type historyBudget interface {
	PrefixBudget(context.Context, string, driver.Input) (int, error)
}

func (s *Server) handoffText(ctx context.Context, cwd string, j *routeInput, w *execution.Session) (string, error) {
	src, _ := s.backends.Lookup(j.member.Instance)
	dst, _ := s.backends.Lookup(j.route.BackendID)
	key := j.member.Key
	var hist driver.History
	var err error
	if w != nil {
		if err = checkWriterIdle(ctx, w); err == nil {
			hist, err = w.ReadLiveHistory(ctx, "")
		}
	} else {
		// A cold handoff is a read. Do not start or resume the source.
		if d, ok := src.Driver.(driver.IdleProver); ok {
			proof, e := d.AcquireIdle(ctx, key)
			if e != nil || proof == nil {
				return "", driver.ErrBusy
			}
			hist, err = src.Driver.ReadHistory(ctx, key, driver.Span{})
			if err == nil {
				err = proof.Check()
			}
			if e = proof.Close(); e != nil {
				return "", e
			}
		} else {
			hist, err = src.Driver.ReadHistory(ctx, key, driver.Span{})
		}
	}
	if err != nil {
		return "", err
	}
	export := src.Driver.(driver.PublicHistory)
	var records []handoff.Record
	for _, r := range hist.Records {
		if (r.Role != "user" && r.Role != "assistant") || strings.TrimSpace(r.Text) == "" {
			continue
		}
		if export.PublicRecord(key, r) {
			records = append(records, handoff.Record{Role: r.Role, Text: r.Text, PublicText: true, Required: r.Role == "user"})
		}
	}
	// Reserve the actual attachments in the transport envelope. They go through
	// ordinary model/image checks, never through the historical text exporter.
	in := nativeInput(j)
	in.Images = nil
	room, err := dst.Driver.(historyBudget).PrefixBudget(ctx, cwd, in)
	if err != nil {
		return "", err
	}
	budget := min(room, s.settings.Load().handoffLimit, ((16<<20)-int(j.bytes)-4096)/6)
	return handoff.Markdown(records, j.v.Text, budget)
}

func (h *handle) startTransfer(j *routeInput) {
	h.proveTransfer(j, time.Now().Add(startTimeout), true)
}

func (h *handle) proveTransfer(j *routeInput, deadline time.Time, retry bool) {
	w := h.routes.writer
	if h.creation != nil || j.op.Intent != "next" || !h.canTransfer(j) || h.busy() || len(h.routes.turns) > 0 || w != nil && w.Source().Key != j.member.Key {
		h.transferFailed(j, "handoff_unavailable")
		return
	}
	id, cwd, activity := h.logicalID, h.state.Cwd, h.routes.activity
	tail, reading := h.routes.tail, h.routes.history.active()
	frozen := *j
	h.goWithTimeout(h.s.ctx, time.Until(deadline), func(ctx context.Context) {
		// The tail check and the history read share the fence below.
		unverified := h.s.ledger.CheckTail(ctx, id) != nil
		var text string
		var err error
		if !unverified {
			text, err = h.s.handoffText(ctx, cwd, &frozen, w)
		}
		h.post(func() {
			if !h.routes.preparing(j) {
				return
			}
			if unverified {
				h.transferFailed(j, "handoff_unverified")
				return
			}
			if err != nil || h.busy() || w != h.routes.writer || h.routes.writeFenced() || h.routes.paused ||
				w != nil && w.Source().Epoch != h.routes.epoch {
				h.transferFailed(j, transferReason(err))
				return
			}
			if h.routes.activity != activity {
				// HistoryStable can arrive after turn settlement. A single
				// new history read on this writer permits one fresh proof,
				// never use of the raced text or a retry after Redirect.
				newRead := !reading && (h.routes.history.active() || h.routes.tail != tail)
				if retry && j.op.OriginID == "" && w != nil && w.ExecutionPolicy().DelayedHistoryStable &&
					h.routes.activity == activity+1 && newRead && time.Now().Before(deadline) {
					h.proveTransfer(j, deadline, false)
					return
				}
				h.transferFailed(j, "handoff_unverified")
				return
			}
			h.createDestination(j, cwd, text)
		})
	})
}

// The source retains its writer and queue until the first send is decided.
// Only the destination actor can advance the operation after Redirect.
func (h *handle) createDestination(j *routeInput, cwd, text string) {
	v := proto.SessionNewParams{Cwd: cwd, RouteID: j.op.Route, Thinking: j.op.Thinking, CreationID: rand.Text()}
	sender, r, id := j.sender, j.route, j.op.ID
	h.ops.Go(func() {
		opened, err := h.s.createRoute(sender, v, r, id)
		var dst *handle
		var target string
		if err == nil {
			target = opened.Session.LogicalID
			dst = h.s.recoveryHandle(target)
		}
		h.post(func() {
			if dst == nil {
				h.transferFailed(j, "target_unverified")
				return
			}
			if !h.routes.preparing(j) || h.routes.paused || h.s.index.Redirect(h.s.ctx, h.logicalID, target, []catalog.Operation{j.op}) != nil {
				dst.post(func() { dst.routes.first = "" })
				h.transferFailed(j, "dispatch_fenced")
				return
			}
			next := *j
			j.dispatch = dispatchRedirected
			next.v.Text = text
			next.v.LocalRoute = true
			next.op.OriginID, next.op.LogicalID = h.logicalID, target
			next.reply = func(a any, e error) {
				h.post(func() { h.destinationResult(j, dst, target, a, e) })
			}
			if !dst.post(func() {
				if dst.routes.first != id || dst.logicalID != target || dst.phase != proto.PhaseLive {
					saved, e := dst.s.index.AdvanceOperation(dst.s.ctx, id, next.op.State, "failed", "", "writer_closed")
					next.respond(statusOf(saved), e)
					return
				}
				dst.routes.first = ""
				next.member = dst.handoffMember(r.BackendID)
				dst.sendRoute(&next)
			}) {
				saved, e := h.s.index.AdvanceOperation(h.s.ctx, id, j.op.State, "failed", "", "writer_closed")
				h.destinationResult(j, dst, target, statusOf(saved), e)
			}
		})
	})
}

// On the destination actor, a private draft still has no catalog member.
// Carry its authenticated key into dispatchBound's writer identity check.
func (h *handle) handoffMember(instance string) catalog.Member {
	m := catalog.Member{Instance: instance}
	if c := h.creation; c != nil && c.instance == instance {
		m.Key = c.key
	}
	return m
}

func (h *handle) forgetPending(ops ...catalog.Operation) {
	h.routes.pending = slices.DeleteFunc(slices.Clone(h.routes.pending), func(o proto.OperationStatus) bool {
		for i := range ops {
			if ops[i].ID == o.OperationID {
				return true
			}
		}
		return false
	})
}

// Move only this sender's consecutive submissions to the same instance.
// Other clients' operations remain on the original actor. Do not copy the
// envelope to the rest of the batch, including after an interrupted send.
func (h *handle) destinationResult(j *routeInput, dst *handle, target string, a any, err error) {
	if h.routes.sending != j || j.dispatch != dispatchRedirected {
		return
	}
	h.routes.sending = nil
	h.forgetPending(j.op)
	status, _ := a.(proto.OperationStatus)
	if status.OperationID == j.op.ID {
		h.notifyReconnected(j.sender, status)
	}
	accepted := err == nil && status.OperationID == j.op.ID && (status.State == "accepted" || status.State == "completed")
	var batch []*routeInput
	var ops []catalog.Operation
	var size int64
	for _, q := range h.routes.queue {
		// An abort during the first ACK cannot undo that send. Leave the
		// rest on the paused source for cancellation or explicit resume.
		if accepted && h.routes.paused {
			break
		}
		if q.sender != j.sender {
			continue
		}
		if q.route.BackendID != j.route.BackendID {
			break
		}
		batch = append(batch, q)
		ops = append(ops, q.op)
		size += q.bytes
	}
	if accepted && len(batch) > 0 {
		from := h.logicalID
		// The destination was just created by this source. It cannot hand
		// back to an existing session. Serialize admission and Redirect in
		// that actor, and wait for ownership to be decided even on shutdown.
		transferErr, ok := askActor(context.Background(), dst, func() error {
			if dst.logicalID != target || !dst.routes.fitsQueue(len(batch), size) {
				return driver.ErrBusy
			}
			if err := dst.s.index.Redirect(dst.s.ctx, from, target, ops); err != nil {
				return err
			}
			// Server-wide memory was already charged on the source.
			dst.routes.queue = append(dst.routes.queue, batch...)
			dst.routes.queueBytes += size
			for _, q := range batch {
				q.op.OriginID, q.op.LogicalID = from, target
				q.member = dst.handoffMember(q.route.BackendID)
				q.v.LocalRoute = true
				dst.notifyOperation(q.op)
			}
			dst.publish()
			dst.pumpRoute()
			return nil
		})
		switch {
		case !ok || transferErr == driver.ErrBusy:
			h.routes.paused = true // Leave the entire batch cancellable at the source.
		case transferErr != nil:
			accepted = false
		default:
			// The destination now owns the inputs. Compare pointers only.
			h.routes.queue = slices.DeleteFunc(h.routes.queue, func(q *routeInput) bool { return slices.Contains(batch, q) })
			h.routes.queueBytes -= size
			h.forgetPending(ops...)
		}
	}
	if !accepted {
		// The destination's pause does not protect the remaining source queue.
		if len(h.routes.queue) > len(batch) {
			h.routes.paused = true
		}
		for _, q := range batch {
			if _, e := h.cancelRoute(q.op.ID); e != nil {
				// The input is still queued. Only an explicit resume may send it.
				h.routes.paused = true
			}
		}
	}
	j.respond(a, err)
	h.publish()
	h.pumpRoute()
	if len(h.subs) == 0 {
		h.lastLeft()
	}
}

// A client may have checked its queued receipt after reconnecting but
// before a target existed. Deliver only operation metadata to that device.
// Approval content still requires an explicit destination subscription.
func (h *handle) notifyReconnected(sender *peer, status proto.OperationStatus) {
	if sender.ctx.Err() != nil {
		h.emitOperation(status, sender)
	}
}

// Encode once for all eligible subscribers. Recovery updates are private
// to the submitting device, even when another device shares the session.
func (h *handle) emitOperation(status proto.OperationStatus, sender *peer) {
	var msg outgoing
	for p := range h.subs {
		if sender != nil && p.device != sender.device {
			continue
		}
		if msg.data == nil {
			msg = event(proto.EventSessionOperationChanged, status)
		}
		p.send(msg)
	}
}
