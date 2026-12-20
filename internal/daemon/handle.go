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
	"github.com/yaocccc/mogu/internal/daemon/extensions/sessionview"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// The actor owns session state. Controller events and
// asynchronous results return through jobs, where the writer and epoch can
// be checked without blocking the actor on a native operation.
type handle struct {
	routes                                    routeState
	s                                         *Server
	id, file                                  string
	logicalID, parentID, source, availability string
	coldMember                                catalog.Member    // native identity selected for this view
	listed                                    proto.SessionInfo // last published metadata, guarded by Server.mu
	jobs                                      chan func()
	done                                      chan struct{}
	state                                     session.State
	routeContext                              *session.RouteContext
	piRoutePending                            uint64 // start/loss event sequence awaiting verified history
	phase                                     proto.Phase
	failure                                   string
	hidden, reconciling                       bool
	selected                                  os.FileInfo // opened inode, checked again before writing
	subs                                      map[*peer]*transcriptWindow
	itemSizes                                 map[int]int    // encoded sizes of items measured for window subscribers
	snapshot                                  proto.Snapshot // actor-owned, use captureSnapshot for background readers
	snapshotShared                            bool
	working                                   session.WorkingState
	dialogs                                   []proto.Dialog
	statuses                                  map[string]string
	widgets                                   []proto.Widget
	inflight                                  int
	retired, checking                         bool
	creation                                  *sessionCreation // actor-owned; pointer publication/removal under s.mu
	notificationGeneration                    uint64           // pinned at primary dispatch, including when notifications are off
	last                                      time.Time
	modified                                  int64
	ops                                       sync.WaitGroup
	turn                                      uint64        // events the actor has handled, see offActor
	parkMu                                    sync.Mutex    // guards the three below: any goroutine delivers
	parked                                    []parkedCall  // requests the actor has yet to handle, see deliver
	parkedBytes                               int           // their sizes
	parkClosed                                bool          // the actor ended and answered them
	arrived                                   chan struct{} // coalesced: requests were delivered
	piExiting                                 atomic.Bool   // Pi exit in progress, for deliver
	indexReading                              bool          // a request's index read is under way off the actor
	indexResult                               *indexRead    // its result, while that request repeats

	piHistoryGap bool // displayed history may be incomplete even after this writer stops
	display      toolProjection
	toolViewWake chan struct{} // coalesced tool view registry changes
	git          *view.GitStatus
	gitAsked     uint64                      // requestGit sequence
	gitSeen      uint64                      // sequence of the applied git status
	transcripts  map[string]*transcriptEntry // subsession recordings by descriptor ID (subsession.go)
	childReports liveChildReports
	toolUpdates  map[string]*backgroundTool
}

func newHandle(s *Server, file, cwd string) *handle {
	h := &handle{s: s, id: rand.Text(), file: file, jobs: make(chan func()), done: make(chan struct{}), phase: proto.PhaseCold, subs: map[*peer]*transcriptWindow{}, last: time.Now(), modified: time.Now().UnixMilli()}
	h.toolViewWake, h.arrived = make(chan struct{}, 1), make(chan struct{}, 1)
	h.notificationGeneration = s.plugins.notificationGeneration()
	h.snapshot.Items = []view.Item{}
	h.state.Cwd = cwd
	h.state.SetExtensionProjection(&sessionview.State{})
	// Pin one projection per run so a reload cannot charge the same batch
	// through two different observers.
	h.working.NewExtensions = func() session.WorkingUsageObserver {
		return newToolUsage(s.plugins.toolViews())
	}
	h.working.Extensions = h.working.NewExtensions()
	return h
}

// startHandle publishes the lookup keys and registers the actor with Close
// under the same lock. A Pi creation has no durable alias until CommitCreate.
func (s *Server) startHandle(h *handle) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if h.file != "" {
		s.files[h.file] = h
	}
	if h.logicalID != "" && h.creation == nil {
		s.byLogical[h.logicalID] = h
	}
	s.handles[h.id] = h
	s.wg.Add(1)
	go h.loop()
	return nil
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

// askActor runs a short synchronous job from outside the actor. jobs is
// unbuffered: a successful post hands fn directly to the loop, which runs
// it before checking shutdown again. Cancellation only stops the wait.
func askActor[T any](ctx context.Context, h *handle, fn func() T) (result T, ok bool) {
	done := make(chan T, 1)
	if !h.post(func() { done <- fn() }) {
		return result, false
	}
	select {
	case v := <-done:
		return v, true
	case <-ctx.Done():
		return result, false
	}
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
	defer h.dropParked()
	h.publish()
	h.requestGit()
	// Only arm a timer if something can expire. Cold handles with no writers
	// have no periodic wakeup or polling cost.
	for !h.retired {
		var alarm *time.Timer
		var tick <-chan time.Time
		when := h.nextAlarm()
		if !when.IsZero() {
			alarm = time.NewTimer(time.Until(when))
			tick = alarm.C
		}
		select {
		case <-h.s.ctx.Done():
			if alarm != nil {
				alarm.Stop()
			}
			return
		case fn := <-h.jobs:
			fn()
		case <-h.arrived:
			if !h.takeDelivered() {
				h.turn-- // a request that waits changes nothing that a pending read was based on
			}
		case <-h.toolViewWake:
			if len(h.subs) > 0 {
				h.publish()
			}
		case <-h.routes.terminalDebt.retryChan():
			h.retryTerminal()
		case <-h.routes.acceptedDebt.retryChan():
			h.retryAccepted()
		case <-h.routes.settle.retryChan():
			h.probeRouteSettlement()
		case <-h.routes.piSettlement.retryChan():
			h.checkPiSettlement()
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
	for _, d := range h.dialogs {
		if d.TimeoutMS > 0 {
			consider(time.UnixMilli(d.Created + int64(d.TimeoutMS)))
		}
	}
	// Approvals racing a trust reply are not in h.dialogs yet, but their
	// original deadlines still apply while the reply is in flight.
	for _, r := range h.routes.dialogs {
		if r.waiting && r.view.TimeoutMS > 0 {
			consider(time.UnixMilli(r.view.Created + int64(r.view.TimeoutMS)))
		}
	}
	if h.s.cfg.IdleTimeout > 0 && h.neutralIdleCandidate() {
		consider(h.last.Add(h.s.cfg.IdleTimeout))
	}
	if h.coldCandidate() {
		consider(h.last.Add(h.s.cfg.ColdGrace))
	}
	for _, e := range h.transcripts {
		if !e.reading {
			consider(e.used.Add(subsessionTranscriptIdle))
		}
	}
	return at
}

// coldCandidate: a read-only view of a file that no connection watches. It
// outlives its last subscriber only by ColdGrace (open-to-subscribe gap,
// reconnects); later requests get not_found and clients re-open by file.
func (h *handle) coldCandidate() bool {
	return !h.routes.hasDebt() && h.routes.writer == nil && !h.routes.hasWork() && !running(h.phase) && len(h.subs) == 0
}

// saved reports whether the session file exists on disk.
func (h *handle) saved() bool {
	_, err := os.Lstat(h.file)
	return err == nil
}

// Drop the projection cache when the last reader leaves, including forced closes.
func (h *handle) removeSubscriber(p *peer) bool {
	if _, ok := h.subs[p]; !ok {
		return false
	}
	delete(h.subs, p)
	if len(h.subs) == 0 {
		h.display = toolProjection{}
	}
	return true
}

// lastLeft runs when a connection explicitly unsubscribed and none is left.
// A read-only view goes at once. An idle running session stops once its
// idleness is confirmed; a busy one keeps running and the idle timeout
// reclaims it after it settles. A dropped connection never gets here.
func (h *handle) lastLeft() {
	if h.routes.hasDebt() || h.routes.hasWork() || h.routes.notice != nil && h.routes.piSettlement != nil {
		return
	}
	if h.routes.writer != nil {
		h.confirmNeutralIdle()
		return
	}
	if h.coldCandidate() {
		h.retire("")
	}
}

// released settles a handle whose Pi instance stopped cleanly. A session
// without a saved conversation has nothing to show and goes (its subscribers
// get session.closed); a saved one stays a read-only view while watched.
func (h *handle) released(why string) {
	if h.routes.writer != nil || running(h.phase) || h.retired {
		return
	}
	if !h.saved() || len(h.subs) == 0 {
		h.retire(why)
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
	return h.observingRun() || len(h.routes.dialogs)+len(h.dialogs) > 0
}

func (h *handle) busy() bool {
	return h.dialogOrRunActive() || h.inflight > 0
}

func (h *handle) expire() {
	now := time.Now()
	h.pollCreation(now)
	if h.neutralIdleCandidate() && h.s.cfg.IdleTimeout > 0 && now.Sub(h.last) >= h.s.cfg.IdleTimeout {
		h.confirmNeutralIdle()
	}
	h.pruneTranscripts(now)
	h.expireRouteDialogs(now)
	if h.coldCandidate() && now.Sub(h.last) >= h.s.cfg.ColdGrace {
		h.retire("")
	}
}

func (h *handle) retire(why string) {
	// A graceful Pi release still owes its waiting requests.
	if h.retired || h.piExiting.Load() || h.routes.terminalDebt != nil {
		return
	}
	if d := h.routes.acceptedDebt; d != nil {
		d.lost = true
		h.retryAccepted()
		if h.routes.hasDebt() {
			return
		}
	}
	h.transcripts = nil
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
	return h.indexReading || h.piExiting.Load()
}

// deliver hands a request to the actor without waiting for it. The caller
// serves a whole connection, and an actor that is busy, or blocked on the
// index, must not hold the frames for other sessions. The actor runs the
// requests in order of arrival once it is not holding: it does not wait for
// the process or the index either, but requests keep their order behind both
// and see the outcome. A request past the bound is refused here. False
// means the actor is gone, as for a job it never took.
func (h *handle) deliver(p *peer, id uint64, size int, lost error, run func()) bool {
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
		if h.piExiting.Load() {
			err = logicalUnavailable("binding_closing")
		}
		p.reply(id, nil, err)
	default:
		select {
		case h.arrived <- struct{}{}:
		default:
		}
	}
	return true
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

// One of the requests may stop Pi or read the index; the rest then wait again.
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

// indexRead is the result of the read that one request waited for.
type indexRead struct {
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
	if m := h.indexResult; m != nil && m.p == p && m.id == f.ID {
		h.indexResult = nil
		if v, ok := m.value.(*T); ok && m.fresh {
			return *v, true
		}
		return read(p.ctx), true
	}
	if h.indexReading {
		// Reached without being delivered, as from a callback. One read at a time.
		h.keep(parkedCall{p: p, id: f.ID, run: again, lost: f.gone}, false)
		return none, false
	}
	turn := h.turn
	h.indexReading = true
	h.ops.Go(func() {
		v := read(p.ctx)
		if !h.post(func() {
			h.indexReading = false
			h.indexResult = &indexRead{p, f.ID, &v, h.turn == turn+1}
			switch {
			case h.retired:
				p.reply(f.ID, nil, f.gone)
			case h.holding(): // a Pi exit began meanwhile
				h.keep(parkedCall{p: p, id: f.ID, run: again, lost: f.gone}, true)
			default:
				again()
			}
			h.indexResult = nil // only for that repeat, whether or not it got this far
			h.runParked()
		}) {
			p.reply(f.ID, nil, f.gone)
		}
	})
	return none, false
}
func (h *handle) refreshSelectedFile() {
	// Remember growth, never replacement or truncation, across reads and exit.
	var st os.FileInfo
	if h.file != "" && h.selected != nil {
		st, _ = os.Lstat(h.file)
	} else if d := h.s.piDeleteOwner(h.coldMember); d != nil {
		st = d.HistorySelection(h.coldMember.Key)
	}
	if st != nil && (h.selected == nil || os.SameFile(st, h.selected) && st.Size() >= h.selected.Size()) {
		h.selected = st
	}
}

func (h *handle) endFailed(err error) {
	h.phase = proto.PhaseFailed
	h.failure = err.Error()
	h.publish()
	h.notify(err)
	h.reconcilePiTail()
}
