package daemon

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// The actor owns session state. Controller events and
// asynchronous results return through jobs, where the writer and epoch can
// be checked without blocking the actor on a native operation.
type handle struct {
	quiet                                     quietItems
	snapshot                                  proto.Snapshot
	routes                                    routeState
	s                                         *Server
	id, file                                  string
	logicalID, parentID, source, availability string
	delegatedBy                               string
	delegatedAt                               int64
	projectCWD                                string            // immutable catalog ownership, independent of writer state
	nativeRef                                 catalog.NativeRef // native identity selected for this view
	listed                                    proto.SessionInfo // last published metadata, guarded by Server.mu
	listedFirstMessage                        string            // bounded search preview, also guarded by Server.mu
	onStart                                   func()            // runs on the actor before initial publish and select
	jobs                                      chan func()
	done                                      chan struct{}
	state                                     session.State
	deferredItems                             map[string]session.DeferredItem       // actor-owned on-demand external payloads keyed by Item.ID
	deferredFlights                           map[deferredFlightKey]*deferredFlight // actor-owned in-flight deferred item hydrations
	routeContext                              *session.RouteContext
	pendingHistorySeq                         uint64 // start/loss event sequence awaiting verified history
	phase                                     proto.Phase
	failure                                   string
	hidden, reconciling                       bool
	selected                                  os.FileInfo // opened inode, checked again before writing
	selectionAttempted                        bool
	subs                                      map[*peer]*transcriptWindow
	working                                   session.WorkingState
	interaction                               sessionInteraction
	inflight                                  int
	retired                                   bool
	creation                                  *sessionCreation // actor-owned; pointer publication/removal under s.mu
	notificationGeneration                    uint64           // pinned at primary dispatch, including when notifications are off
	last                                      time.Time        // handle access, for ColdGrace
	modified                                  int64
	lastUserAt                                int64
	ops                                       sync.WaitGroup
	turn                                      uint64        // events the actor has handled, see offActor
	parkMu                                    sync.Mutex    // guards the three below: any goroutine delivers
	parked                                    []parkedCall  // requests the actor has yet to handle, see deliver
	parkedBytes                               int           // their sizes
	parkClosed                                bool          // the actor ended and answered them
	arrived                                   chan struct{} // coalesced: requests were delivered
	gracefulExit                              atomic.Bool   // Graceful exit in progress, for deliver
	index                                     indexRead

	// Actor-owned, pinned until publication. The canonical snapshot and
	// retained plugin snapshots never contain presentations.
	displayViews *toolview.Registry
	toolViewWake chan struct{} // coalesced tool view registry changes
	git          *view.GitStatus
	gitAsked     uint64 // requestGit sequence
	gitSeen      uint64 // sequence of the applied git status
}

// Advance actor lifecycle transitions before deriving and broadcasting
// presentation. Pure presentation refreshes call refreshPresentation directly
// so they never trigger settlement or mutate idle tracking.
func (h *handle) publish() {
	h.signalWakeReady()
	h.reconcileLifecycle()
	h.refreshPresentation()
}

func (h *handle) signalWakeReady() {
	if h.routes.wakeReady != nil && !h.wakeBlocked() {
		close(h.routes.wakeReady)
		h.routes.wakeReady = nil
	}
}

func (h *handle) reconcileLifecycle() {
	// Don't count a visibly busy writer while its actor is still handling
	// the request (for example resolving a newly dispatched route).
	if h.routes.idle.wake != nil && !h.neutralIdleCandidate() {
		h.endIdle()
	}
}

// Derive presentation from current actor facts, commit the projection, update
// the live session summary and emit patches to subscribers. Never initiates
// business transitions.
func (h *handle) refreshPresentation() {
	refresh := h.refreshToolProjection()
	h.schedulePresentationEvidence()
	first := h.firstMessage()
	m := h.sessionMeta(first)
	infoChanged := h.snapshot.Meta.SessionInfo != m.SessionInfo
	p, changed := h.advanceSnapshot(&m, h.quiet.visible(h.state.Items, h.routes.stableN), refresh)
	if !changed {
		return
	}
	if infoChanged {
		h.s.update(h, m.SessionInfo, first)
	}
	h.emitProjectedPatch(p, refresh)
}

func newHandle(s *Server, file, cwd string) *handle {
	h := &handle{s: s, id: rand.Text(), file: file, jobs: make(chan func()), done: make(chan struct{}), phase: proto.PhaseCold, subs: map[*peer]*transcriptWindow{}, last: time.Now(), modified: time.Now().UnixMilli()}
	h.toolViewWake, h.arrived = make(chan struct{}, 1), make(chan struct{}, 1)
	h.notificationGeneration = s.plugins.notificationGeneration()
	h.snapshot.Items = []view.Item{}
	h.state.Cwd = cwd
	return h
}

// Start the timeout when the worker runs. The parent is the daemon for
// accepted operations and the requesting peer for cancellable probes.
// As with h.ops.Go, return state changes to the actor through post.
func (h *handle) goWithTimeout(parent context.Context, timeout time.Duration, run func(context.Context)) {
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(parent, timeout)
		defer cancel()
		run(ctx)
	})
}

func (h *handle) post(job func()) bool {
	select {
	case <-h.done:
		return false
	case <-h.s.ctx.Done():
		return false
	case h.jobs <- job:
		return true
	}
}

// askActor budgets both the unbuffered handoff and the reply. Don't start
// work for an expired caller. Once started, fn runs to completion; use
// the daemon context for publication that must outlive a requesting peer.
func askActor[T any](ctx context.Context, h *handle, fn func() T) (result T, ok bool) {
	done := make(chan T, 1)
	select {
	case <-ctx.Done():
	case <-h.done:
	case <-h.s.ctx.Done():
	case h.jobs <- func() {
		if ctx.Err() == nil {
			done <- fn()
		}
	}:
		select {
		case v := <-done:
			return v, ctx.Err() == nil
		case <-ctx.Done():
		}
	}
	return result, false
}

func (h *handle) touch() { h.last = time.Now() }
func (h *handle) emit(name string, v any) {
	if len(h.subs) == 0 {
		return
	}
	msg := event(name, v)
	for p := range h.subs {
		p.send(msg)
	}
}
func (h *handle) notify(err error) {
	if err != nil {
		h.emit(proto.EventSessionNotify, proto.Notify{Session: h.id, Level: "error", Message: err.Error()})
	}
}
func (h *handle) loop() {
	defer h.s.wg.Done()
	defer h.ops.Wait()
	defer h.endRoutes()
	defer close(h.done)
	defer h.cancelAllDeferred()
	defer h.dropParked()
	defer h.endIdle()
	if h.onStart != nil {
		h.onStart()
		h.onStart = nil
	}
	h.publish()
	h.requestGit()
	// Only arm a timer if something can expire. Cold handles with no writers
	// have no periodic wakeup or polling cost. Reuse one timer across iterations.
	var alarm *time.Timer
	defer func() {
		if alarm != nil {
			alarm.Stop()
		}
	}()
	for !h.retired {
		var tick <-chan time.Time
		if when := h.nextAlarm(); !when.IsZero() {
			d := max(time.Until(when), 0)
			if alarm == nil {
				alarm = time.NewTimer(d)
			} else {
				alarm.Reset(d)
			}
			tick = alarm.C
		} else if alarm != nil {
			alarm.Stop()
		}
		select {
		case <-h.s.ctx.Done():
			return
		case fn := <-h.jobs:
			fn()
		case <-h.arrived:
			if !h.takeDelivered() {
				h.turn-- // a request that waits changes nothing that a pending read was based on
			}
		case <-h.routes.idle.wake:
			h.turn-- // only the alarm changed
		case <-h.toolViewWake:
			if len(h.subs) > 0 {
				h.refreshPresentation()
			}
		case <-h.routes.terminalDebt.retryChan():
			h.retryTerminal()
		case <-h.routes.acceptedDebt.retryChan():
			h.retryAccepted()
		case <-h.routes.settle.retryChan():
			h.probeRouteSettlement()
		case <-tick:
			h.expire()
		}
		if alarm != nil {
			alarm.Stop()
		}
		h.turn++
	}
}
func (h *handle) nextAlarm() time.Time {
	var at time.Time
	consider := func(t time.Time) {
		if at.IsZero() || t.Before(at) {
			at = t
		}
	}
	if h.creation != nil && h.phase == proto.PhaseLive {
		consider(h.creation.nextProbe)
	}
	if deadline := h.interaction.nextDeadline(); !deadline.IsZero() {
		consider(deadline)
	}
	// Start the full interval when work settles, even if the last client
	// request was long ago. Reads and changes of subscribers do not reset it.
	if timeout := h.s.cfg.IdleTimeout; timeout > 0 && h.neutralIdleCandidate() {
		if h.routes.idle.deadline.IsZero() {
			h.startIdle()
		}
		if !h.routes.idle.checking {
			consider(h.idleAlarm())
		}
	} else {
		h.endIdle()
	}
	if h.coldCandidate() {
		consider(h.last.Add(h.s.cfg.ColdGrace))
	}
	return at
}

// coldCandidate: a read-only view of a file that no connection watches. It
// outlives its last subscriber only by ColdGrace (open-to-subscribe gap,
// reconnects); later requests get not_found and clients re-open by file.
func (h *handle) coldCandidate() bool {
	return len(h.subs) == 0 && h.coldWithoutWriter()
}

func (h *handle) coldWithoutWriter() bool {
	r := &h.routes
	return !running(h.phase) && r.writer == nil && !r.inFlight() && !r.hasDebt() && !r.mutating()
}

// coldReopenable reports whether a handle owns no live writer, pending open,
// in-flight work, unsettled debt, cleanup fence, mutation barrier, or
// unpublished draft, so openLogical may safely retire and reopen it.
func (h *handle) coldReopenable() bool {
	r := &h.routes
	return h.creation == nil && !r.writeFenced() && h.coldWithoutWriter()
}

// Drop the projection cache when the last reader leaves, including forced closes.
func (h *handle) removeSubscriber(p *peer) bool {
	if _, ok := h.subs[p]; !ok {
		return false
	}
	h.cancelPeerDeferred(p)
	delete(h.subs, p)
	if len(h.subs) == 0 {
		h.displayViews = nil
	}
	return true
}

// Only an unwatched read-only view retires immediately. A live writer
// keeps the same idle deadline with or without subscribers.
func (h *handle) lastLeft() {
	if h.coldCandidate() {
		h.retire("")
	}
}

func (h *handle) emptyRemoved() {
	if c := h.creation; c != nil {
		// Shutdown cancels the server context before actors clean up. The
		// private index remains open until all actors have joined.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(h.s.ctx), time.Second)
		err := h.s.index.DiscardEmptyCreate(ctx, c.op)
		cancel()
		if err != nil {
			h.s.mu.Lock()
			h.s.cleanupErr = errors.Join(h.s.cleanupErr, err)
			h.s.mu.Unlock()
		}
	}
	h.s.changed()
}

func (h *handle) dialogOrRunActive() bool {
	return h.observingRun() || h.interaction.active()
}

func (h *handle) busy() bool {
	return h.dialogOrRunActive() || h.inflight > 0
}

func (h *handle) expire() {
	now := time.Now()
	h.pollCreation(now)
	if !h.routes.idle.deadline.IsZero() && !now.Before(h.idleAlarm()) {
		h.confirmNeutralIdle()
	}
	h.expireRouteDialogs(now)
	if h.coldCandidate() && now.Sub(h.last) >= h.s.cfg.ColdGrace {
		h.retire("")
	}
}

func (h *handle) retire(why string) {
	// A graceful release still owes its waiting requests.
	if h.retired || h.gracefulExit.Load() || h.routes.terminalDebt != nil {
		return
	}
	if d := h.routes.acceptedDebt; d != nil {
		d.detach()
		h.retryAccepted()
		if h.routes.hasDebt() {
			return
		}
	}
	h.cancelAllDeferred()
	h.emit(proto.EventSessionClosed, proto.SessionClosed{Session: h.id, Reason: why})
	h.s.remove(h)
	h.retired = true
}

// parkedCall is a request the actor has yet to handle: it has not looked,
// or the request waits for a graceful exit or behind another request's index
// read. lost is the reply of a request whose handle is gone,
// as for a job the actor never took.
type parkedCall struct {
	p    *peer
	id   uint64
	size int
	run  func()
	lost error
}

const maxParkedCalls = 32

// holding reports whether requests must wait: for a graceful exit, or for the
// index read of the request before them.
func (h *handle) holding() bool {
	return h.index.phase == indexReading || h.gracefulExit.Load()
}

// deliver hands a request to the actor without waiting for it. The caller
// serves a whole connection, and an actor that is busy, or blocked on the
// index, must not hold the frames for other sessions. The actor runs the
// requests in order of arrival once it is not holding: it does not wait for
// the process or the index either, but requests keep their order behind both
// and see the outcome. A request past the bound is refused here. False
// means the actor is gone, as for a job it never took.
func (h *handle) deliver(p *peer, f proto.Frame, lost error, run func()) bool {
	id, size := f.ID, len(f.Params)
	h.parkMu.Lock()
	gone := h.parkClosed
	full := len(h.parked) >= maxParkedCalls || h.parkedBytes+size > rpcReadLimit
	if !gone && !full {
		h.parkedBytes += size
		h.parked = append(h.parked, parkedCall{p, id, size, run, lost})
	}
	h.parkMu.Unlock()
	switch {
	case gone:
		return false
	case full:
		err := problem(proto.CodeBusy, "too many pending requests")
		if h.gracefulExit.Load() {
			err = logicalUnavailable("binding_closing")
		}
		p.reply(id, nil, admissionError(f.Method, err))
	default:
		select {
		case h.arrived <- struct{}{}:
		default:
		}
	}
	return true
}

// Only reports target the verified parent itself. A report delivered during
// graceful exit still waits here, before admission can register wakeReady.
func (h *handle) hasParkedReport() bool {
	h.parkMu.Lock()
	defer h.parkMu.Unlock()
	for _, c := range h.parked {
		if c.p.delegateParent != "" && c.p.delegateParent == h.logicalID && c.p.ctx.Err() == nil {
			return true
		}
	}
	return false
}

// takeDelivered runs the delivered requests, and reports false if they must
// wait instead: the end of the exit or of the read runs them.
func (h *handle) takeDelivered() bool {
	if h.holding() {
		return false
	}
	h.runParked()
	return true
}

// One of the requests may stop the writer or read the index; the rest then wait again.
func (h *handle) runParked() {
	for !h.holding() {
		h.parkMu.Lock()
		if len(h.parked) == 0 {
			h.parked = nil
			h.parkMu.Unlock()
			return
		}
		c := h.parked[0]
		h.parked[0] = parkedCall{}
		h.parked, h.parkedBytes = h.parked[1:], h.parkedBytes-c.size
		h.parkMu.Unlock()
		if h.retired {
			c.p.reply(c.id, nil, c.lost)
		} else {
			c.run()
		}
	}
}

// keep makes a request that the actor had begun wait with the delivered
// ones, ahead of them if they arrived after it. It is not counted again.
func (h *handle) keep(c parkedCall, first bool) {
	h.parkMu.Lock()
	defer h.parkMu.Unlock()
	if first {
		h.parked = append([]parkedCall{c}, h.parked...)
	} else {
		h.parked = append(h.parked, c)
	}
}

// The actor is going away with requests still waiting. Later ones are not taken.
func (h *handle) dropParked() {
	h.parkMu.Lock()
	calls := h.parked
	h.parked, h.parkedBytes, h.parkClosed = nil, 0, true
	h.parkMu.Unlock()
	for _, c := range calls {
		c.p.reply(c.id, nil, c.lost)
	}
}

type indexPhase uint8

const (
	indexIdle indexPhase = iota
	indexReading
	indexReplaying
)

// The result belongs only to the immediate repeat of the original request.
type indexRead struct {
	phase indexPhase
	p     *peer
	id    uint64
	value any  // *T of the offActor call
	fresh bool // the actor handled nothing else since the read began
}

// offActor returns what read finds in the index for the request f, without
// the actor waiting for it. The first call starts read on h.ops and reports
// false: the caller returns without replying, and again repeats the request
// from its start when the result is in. Requests that arrive meanwhile wait
// behind it (see deliver), so the repeat finds the state the first attempt saw
// and reaches this call again, which now returns the result. If the actor
// handled any other event in between, the result is discarded and read runs
// here, on the actor, as it did before. ctx is the peer's.
func offActor[T any](h *handle, p *peer, f sessionCall, again func(), read func(context.Context) T) (T, bool) {
	var none T
	if m := h.index; m.phase == indexReplaying && m.p == p && m.id == f.ID {
		h.index = indexRead{}
		if v, ok := m.value.(*T); ok && m.fresh {
			return *v, true
		}
		return read(p.ctx), true
	}
	if h.index.phase == indexReading {
		// Reached without being delivered, as from a callback. One read at a time.
		h.keep(parkedCall{p: p, id: f.ID, run: again, lost: f.gone}, false)
		return none, false
	}
	turn := h.turn
	h.index = indexRead{phase: indexReading}
	h.ops.Go(func() {
		v := read(p.ctx)
		if !h.post(func() {
			h.index = indexRead{phase: indexReplaying, p: p, id: f.ID, value: &v, fresh: h.turn == turn+1}
			switch {
			case h.retired:
				p.reply(f.ID, nil, f.gone)
			case h.holding(): // a graceful exit began meanwhile
				h.keep(parkedCall{p: p, id: f.ID, run: again, lost: f.gone}, true)
			default:
				again()
			}
			// A repeat may consume its result and start another index read.
			if h.index.phase == indexReplaying {
				h.index = indexRead{}
			}
			h.runParked()
		}) {
			p.reply(f.ID, nil, f.gone)
		}
	})
	return none, false
}

// ownerInstance returns the backend instance that owns this handle's native
// history, falling back to the reserved creation instance before publication.
func (h *handle) ownerInstance() string {
	if c := h.creation; c != nil {
		return c.instance
	}
	return h.source
}

// sameOrGrownFile reports whether current is the same file inode as base and
// has not been truncated. Use session.SameFileVersion when exact size and mtime
// equality are required instead.
func sameOrGrownFile(base, current os.FileInfo) bool {
	return base != nil && current != nil && os.SameFile(base, current) && current.Size() >= base.Size()
}

func (h *handle) refreshSelectedFile() {
	// Remember growth, never replacement or truncation, across reads and exit.
	var st os.FileInfo
	if h.file != "" && h.selected != nil {
		st, _ = os.Lstat(h.file)
	} else if d := h.s.fileDeleteOwner(h.nativeRef); d != nil {
		st = d.HistorySelection(h.nativeRef.Key)
	} else if h.s.backends != nil && h.nativeRef.Availability == "available" && (!h.selectionAttempted || h.selected != nil) {
		// Never turn a failed selection at open into authority on close.
		h.selectionAttempted = true
		i, _ := h.s.backends.Lookup(h.nativeRef.Instance)
		if d, ok := deletionStore(i.Driver).(selectedNativeDeleter); ok {
			st = d.DeletionSelection(h.nativeRef.Key)
		}
	}
	if st != nil && (h.selected == nil || sameOrGrownFile(h.selected, st)) {
		h.selected = st
	}
}

func (h *handle) endFailed(err error) {
	h.phase = proto.PhaseFailed
	h.failure = err.Error()
	h.publish()
	h.notify(err)
	h.reconcileIdleTail()
}
