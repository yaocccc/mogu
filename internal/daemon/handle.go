package daemon

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/extensions/sessionview"
	"github.com/yaocccc/mogu/internal/daemon/extensions/worker"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// Only the actor reads/writes fields below done. The actor never waits for a
// Pi response: commands, snapshot queries, startup loading, idle checks and
// context statistics run in h.ops goroutines and post their result back with
// the client they used. A result whose client is no longer h.client, or whose
// event revision/epoch was overtaken, is discarded. The actor therefore keeps
// draining Pi events, so a burst can never stall the response it awaits.
type handle struct {
	routes                                    routeState
	s                                         *Server
	id, file                                  string
	logicalID, parentID, source, availability string
	logicalOnly                               bool
	timelineMembers                           []catalog.Member  // immutable for the lifetime of this segmented reader
	coldMember                                catalog.Member    // immutable native identity for a single fileless reader
	listed                                    proto.SessionInfo // last published metadata, guarded by Server.mu
	jobs                                      chan func()
	done                                      chan struct{}
	state                                     session.State
	routeContext                              *session.RouteContext
	piRoutePending                            uint64 // start/loss event sequence awaiting verified history
	client                                    *rpc.Client
	batches                                   <-chan []rpc.Event
	phase                                     proto.Phase
	failure                                   string
	barrierErr                                error // a bridge that wasn't primed before work can't prove deferred work ended
	hidden, reconciling                       bool
	selected                                  os.FileInfo                 // opened inode, checked again before writing
	subs                                      map[*peer]*transcriptWindow // nil value: legacy full subscription
	encodedItems                              int
	sizeRevision                              uint64
	sizeTracked                               bool
	itemSizes                                 map[int]int    // encoded sizes of items measured for window subscribers
	snapshot                                  proto.Snapshot // actor-owned, use captureSnapshot for background readers
	snapshotShared                            bool
	working                                   session.WorkingState
	dialogs                                   []proto.Dialog
	statuses                                  map[string]string
	widgets                                   []proto.Widget
	inflight                                  int
	retired, pendingRun, checking             bool
	creation                                  *piCreation // actor-owned; pointer publication/removal under s.mu
	created                                   bool        // made by session.new: an empty file is discarded, not left behind
	settled                                   uint64
	notificationGeneration                    uint64 // pinned at primary dispatch, including when notifications are off
	last                                      time.Time
	modified                                  int64
	ops                                       sync.WaitGroup
	lastWrite                                 <-chan struct{}

	rev           uint64        // counts applied non-UI events; snapshot queries must not be overtaken
	startWaiters  []func(error) // requests waiting for PhaseStarting to end
	refreshSeq    uint64        // last started snapshot refresh
	refreshing    uint64        // sequence of the refresh in flight, zero when none
	refreshAgain  bool          // a refresh was requested or overtaken while one was in flight
	refreshAfter  []refreshWaiter
	skipEntries   bool // this Pi's get_entries exceeded the stdout frame limit
	piHistoryGap  bool // displayed history may be incomplete even after this writer stops
	ctxStats      contextStats
	extensions    handleExtensions
	extensionWake chan struct{} // coalesced plugin configuration changes
	git           *view.GitStatus
	gitAsked      uint64 // requestGit sequence
	gitSeen       uint64 // sequence of the applied git status
	fast          handleFast
	transcripts   map[string]*transcriptEntry // Worker recordings by descriptor id (worker_transcript.go)
	workerReports map[string]map[int]string   // live Pi tool -> task index -> recording ID; not restored from history
}

type refreshWaiter struct {
	seq uint64 // runs once the refresh with this sequence (or a later one) finished
	fn  func()
}

func newHandle(s *Server, file, cwd string) *handle {
	h := &handle{s: s, id: rand.Text(), file: file, jobs: make(chan func()), done: make(chan struct{}), phase: proto.PhaseCold, subs: map[*peer]*transcriptWindow{}, last: time.Now(), modified: time.Now().UnixMilli()}
	h.extensionWake = make(chan struct{}, 1)
	h.notificationGeneration = s.plugins.notificationGeneration()
	h.snapshot.Items = []view.Item{}
	h.state.Cwd = cwd
	h.state.SetExtensionProjection(&sessionview.State{})
	// Worker subtask usage joins the working line; every run (Reset on
	// agent_start, Dismiss) gets a fresh tracker.
	h.working.NewExtensions = func() session.WorkingUsageObserver { return new(worker.UsageTracker) }
	h.working.Extensions = h.working.NewExtensions()
	return h
}

// startHandle publishes the lookup keys and registers the actor with Close
// under the same lock. A Pi creation has no durable alias until CommitCreate.
func (s *Server) startHandle(h *handle, blockLegacy bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if h.file != "" {
		if h.created && s.files[h.file] != nil {
			return logicalUnavailable("path_in_use")
		}
		s.files[h.file] = h
	}
	if h.logicalID != "" && h.creation == nil {
		s.byLogical[h.logicalID] = h
	}
	if blockLegacy {
		s.legacyBlocked[h.id] = true
	}
	s.handles[h.id] = h
	s.wg.Add(1)
	go h.loop()
	return nil
}

func (h *handle) preview() error {
	hdr, prepared, err := h.state.SnapshotPreparation().PrepareFile(h.file)
	if err != nil {
		return err
	}
	if h.state.ID != "" && h.state.ID != hdr.ID {
		return errors.New("session identity changed")
	}
	h.state.ApplySnapshot(prepared)
	h.piHistoryGap = prepared.HistoryIncomplete()
	h.state.ID, h.state.File, h.state.Cwd = hdr.ID, h.file, hdr.Cwd
	// Model and thinking come from history; display hints fill the rest, the
	// same values models.preview{file} reports. Pi replaces them once live.
	pi.ReadPreviewConfig(h.s.cfg.AgentDir, h.state.Cwd).Apply(&h.state)
	if st, err := os.Stat(h.file); err == nil {
		h.selected = st
		h.modified = st.ModTime().UnixMilli()
	}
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
	defer h.finishStart(problem(proto.CodeShuttingDown, "session closed while Pi was starting"))
	defer func() {
		h.fastRelease(problem(proto.CodeShuttingDown, "session closed before the command was sent"), true)
		h.s.fast.register(h, false)
	}()
	defer func() {
		if h.client != nil {
			if err := h.client.Close(); err != nil {
				h.s.mu.Lock()
				h.s.cleanupErr = errors.Join(h.s.cleanupErr, err)
				h.s.mu.Unlock()
				return
			}
			h.client = nil
		}
		if !h.retired {
			h.discardEmpty() // daemon shutdown
		}
	}()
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
		case <-h.extensionWake:
			if len(h.subs) > 0 {
				h.publish()
			}
		case batch, ok := <-h.batches:
			if !ok {
				err := h.client.Err()
				if err == nil {
					err = io.EOF
				}
				h.failed(err)
			} else {
				h.apply(batch)
			}
		case <-h.routes.terminalRetry:
			h.retryTerminal()
		case <-h.routes.acceptedRetry:
			h.retryAccepted()
		case <-h.routes.settleRetry:
			h.probeRouteSettlement()
		case <-h.routes.piRetry:
			h.checkPiSettlement()
		case <-tick:
			h.expire()
		}
		if alarm != nil {
			alarm.Stop()
		}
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
	if h.idleCandidate() || (h.s.cfg.IdleTimeout > 0 && h.neutralIdleCandidate()) {
		consider(h.last.Add(h.s.cfg.IdleTimeout))
	}
	if h.coldCandidate() {
		consider(h.last.Add(h.s.cfg.ColdGrace))
	}
	for _, e := range h.transcripts {
		if !e.reading {
			consider(e.used.Add(workerTranscriptIdle))
		}
	}
	return at
}

// coldCandidate: a read-only view of a file that no connection watches. It
// outlives its last subscriber only by ColdGrace (open-to-subscribe gap,
// reconnects); later requests get not_found and clients re-open by file.
func (h *handle) coldCandidate() bool {
	return !h.routes.hasDebt() && h.routes.writer == nil && !h.routes.hasWork() && h.client == nil && !running(h.phase) && len(h.subs) == 0 && len(h.startWaiters) == 0
}

// saved reports whether the session file exists on disk.
func (h *handle) saved() bool {
	_, err := os.Lstat(h.file)
	return err == nil
}

// Every way a reader leaves (unsubscribe, disconnect, forced close) drops
// extension state with the last one, so a new subscriber never receives an
// old stream's views. emitPatch calls this while publishing, so it must not
// publish: with nobody left to tell, advance the retained snapshot as an
// unsent patch would. Earlier snapshot copies are not modified.
func (h *handle) removeSubscriber(p *peer) bool {
	if _, ok := h.subs[p]; !ok {
		return false
	}
	delete(h.subs, p)
	if len(h.subs) == 0 {
		h.syncExtensions()
		if h.snapshot.Meta.Extensions != nil {
			h.snapshot.Meta.Extensions = nil
			h.snapshot.Revision++
		}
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
	switch {
	case h.coldCandidate():
		h.retire("")
	case h.phase == proto.PhaseLive && !h.busy() && h.barrierErr == nil && !h.checking:
		c := h.client
		h.mayClose(false, func(err error) {
			if err != nil || c != h.client || h.phase != proto.PhaseLive || len(h.subs) > 0 {
				return // busy or watched again: keep running
			}
			if h.stop() == nil {
				h.released("")
			}
		})
	}
}

// released settles a handle whose Pi instance stopped cleanly. A session
// without a saved conversation has nothing to show and goes (its subscribers
// get session.closed); a saved one stays a read-only view while watched.
func (h *handle) released(why string) {
	if h.client != nil || running(h.phase) || h.retired {
		return
	}
	if h.discardEmpty() || !h.saved() || len(h.subs) == 0 {
		h.retire(why)
	}
}

// discardEmpty removes the file of a session.new handle if Pi never wrote a
// conversation to it (Pi writes the header of an explicit empty file at
// startup). Only the file this handle created is removed, and only after
// the writer stops. It reports whether the file is gone.
func (h *handle) discardEmpty() bool {
	if !h.created || h.client != nil {
		return false
	}
	st, err := os.Lstat(h.file)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil || h.selected == nil || !os.SameFile(st, h.selected) || !pi.SingleLink(st) || !st.Mode().IsRegular() || st.Size() > emptySessionLimit || pirpc.HasConversation(h.file) || !h.removeEmptyFile(st) {
		return false
	}
	h.emptyRemoved()
	return true
}

// Recheck the selected file and its contents immediately before removal.
func (h *handle) removeEmptyFile(observed os.FileInfo) bool {
	if _, err := h.s.sessionPath(h.file, false); err != nil {
		return false
	}
	st, err := os.Lstat(h.file)
	if err != nil || !st.Mode().IsRegular() || st.Size() != observed.Size() || !pi.SingleLink(st) || !os.SameFile(st, observed) {
		return false
	}
	if st.Size() == 0 {
		return os.Remove(h.file) == nil
	}
	if h.state.ID == "" || pirpc.HasConversation(h.file) {
		return false
	}
	m, err := session.InspectSelectedMutationFile(h.file, h.state.ID, session.SelectedMutationIdentity(h.file, st))
	return err == nil && m.Delete() == nil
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

// A header plus settings entries is small; anything larger is kept untouched.
const emptySessionLimit = 256 << 10

func (h *handle) dialogOrRunActive() bool {
	return h.runActive() || len(h.routes.dialogs)+len(h.dialogs)+len(h.state.Steering)+len(h.state.FollowUp) > 0
}

func (h *handle) busy() bool {
	return h.dialogOrRunActive() || len(h.fast.waiters)+h.inflight > 0
}
func (h *handle) idleCandidate() bool {
	return !h.routes.hasDebt() && h.routes.writer == nil && !h.routes.hasWork() && (h.routes.notice == nil || h.routes.piSettlement == nil) && h.s.cfg.IdleTimeout > 0 && h.barrierErr == nil && h.phase == proto.PhaseLive && len(h.subs) == 0 && !h.busy() && !h.checking
}
func (h *handle) expire() {
	now := time.Now()
	h.pollCreation(now)
	if h.neutralIdleCandidate() && h.s.cfg.IdleTimeout > 0 && now.Sub(h.last) >= h.s.cfg.IdleTimeout {
		h.confirmNeutralIdle()
	}
	h.pruneTranscripts(now)
	h.expireRouteDialogs(now)
	n := len(h.dialogs)
	h.dialogs = slices.DeleteFunc(h.dialogs, func(d proto.Dialog) bool { return d.TimeoutMS > 0 && d.Created+int64(d.TimeoutMS) <= now.UnixMilli() })
	if n != len(h.dialogs) {
		h.touch()
		h.publish()
	}
	if h.coldCandidate() && now.Sub(h.last) >= h.s.cfg.ColdGrace {
		h.retire("")
		return
	}
	if !h.idleCandidate() || now.Sub(h.last) < h.s.cfg.IdleTimeout {
		return
	}
	c, stamp := h.client, h.last
	h.checking = true
	h.ops.Go(func() {
		ok, err := h.confirmIdle(c)
		h.post(func() {
			if c != h.client {
				return
			}
			h.checking = false
			if ok && h.idleCandidate() && h.last == stamp && h.drainBeforeStop() && h.last == stamp {
				if h.stop() == nil {
					h.released("idle")
				}
			} else {
				h.touch()
				if err != nil {
					h.notify(err)
				}
			}
		})
	})
}
func (h *handle) confirmIdle(c *rpc.Client) (bool, error) {
	ctx, cancel := context.WithTimeout(h.s.ctx, 10*time.Second)
	defer cancel()
	return pirpc.ConfirmIdle(ctx, c)
}

// Native responses and event batches have independent delivery paths. Apply
// queued events before committing an idle verdict. A hot stream is busy, not
// a reason to monopolize the actor while attempting to drain it.
func (h *handle) drainBeforeStop() bool {
	for range 8 {
		select {
		case batch, ok := <-h.batches:
			if !ok {
				return false
			}
			h.apply(batch)
			if h.phase != proto.PhaseLive || h.busy() {
				return false
			}
		default:
			return true
		}
	}
	return false
}
func (h *handle) retire(why string) {
	if h.retired || len(h.routes.terminalDebt) != 0 || h.routes.checkpoint != nil && h.routes.writer != nil {
		return
	}
	if d := h.routes.acceptedDebt; d != nil {
		d.lost = true
		h.retryAccepted()
		if h.routes.hasDebt() {
			return
		}
	}
	h.discardEmpty()
	h.transcripts = nil
	h.emit(proto.EventSessionClosed, proto.SessionClosed{Session: h.id, Reason: why})
	h.s.remove(h)
	h.retired = true
}
func (h *handle) resetLive() {
	h.routes.notice = nil
	// A next requeued by a lost preflight read waits only for the settlement
	// timer cleared here; pause it so clients can resume it explicitly.
	r := &h.routes
	deferred := r.piSettlement != nil && len(r.queue) > 0 && r.queue[0].piBackoff > 0
	h.clearPiSettlement()
	if h.routes.selected != "" {
		_ = h.interruptRouteOperations()
	}
	if deferred && len(r.queue) > 0 {
		r.paused = true
	}
	// Late results of the old client are ignored by their client check. Release
	// commands awaiting its refresh now: their acknowledgements are settled.
	h.refreshing, h.refreshAgain = 0, false
	h.skipEntries = false
	// WriterStopped clears run state, not the need for a final history read.
	h.piHistoryGap = h.piHistoryGap || h.runActive()
	h.flushRefreshWaiters(^uint64(0))
	h.ctxStats.client, h.ctxStats.pending = nil, false
	h.fastReset(problem(proto.CodeUnknown, "Pi stopped before the command was sent; not sent"))
	h.batches = nil
	h.lastWrite = nil
	h.transcripts = nil // recordings are read through this Pi only
	h.workerReports = nil
	h.barrierErr = nil
	h.dialogs = nil
	h.statuses = nil
	h.widgets = nil
	h.pendingRun = false
	h.checking = false
	if h.working.Active {
		h.working.Dismiss()
	} // retain settled statistics across idle reclamation
	h.state.WriterStopped()
}
func (h *handle) stop() error {
	if h.client == nil {
		h.reconcilePiTail()
		return nil
	}
	h.phase = proto.PhaseStopping
	h.publish()
	err := h.closeWriter()
	h.resetLive()
	h.finishStart(problem(proto.CodeUnknown, "Pi stopped while starting; command not sent"))
	if err != nil {
		h.phase = proto.PhaseFailed
		h.failure = err.Error()
		h.notify(err)
	} else {
		h.phase = proto.PhaseCold
		h.failure = ""
	}
	h.publish()
	h.reconcilePiTail()
	return err
}
func (h *handle) closeWriter() error {
	err := h.client.Close()
	h.client = nil
	h.refreshClosedFile()
	return err
}
func (h *handle) refreshClosedFile() {
	// Bind subsequent starts to the same append-only history after Pi flushes.
	if st, e := os.Lstat(h.file); e == nil && h.selected != nil && os.SameFile(st, h.selected) && st.Size() >= h.selected.Size() {
		h.selected = st
	}
}
func (h *handle) failed(err error) {
	if h.client != nil {
		err = errors.Join(err, h.closeWriter())
	}
	h.resetLive()
	h.phase = proto.PhaseFailed
	h.failure = err.Error()
	h.publish()
	h.notify(err)
	h.finishStart(err)
	h.reconcilePiTail()
}
