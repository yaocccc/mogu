package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/extensions/sessionview"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

const (
	startTimeout   = 20 * time.Second
	refreshTimeout = 20 * time.Second
	// A start whose snapshot keeps being overtaken by events accepts the
	// latest one after this many attempts and refreshes again once live.
	startAttempts = 3
)

// ensureLive calls then once the handle is live or starting failed. Only
// spawning Pi happens on the actor; the initial queries run outside it.
func (h *handle) ensureLive(then func(error)) {
	switch {
	case h.routes.piClosing != nil || h.routes.cleanupFenced:
		then(logicalUnavailable("binding_closing"))
		return
	case h.usesController():
		then(logicalUnavailable("read_only"))
		return
	case h.phase == proto.PhaseCold && !filepath.IsAbs(h.state.Cwd):
		then(logicalUnavailable("unlocated_cwd"))
		return
	case h.phase == proto.PhaseLive:
		then(nil)
		return
	case h.phase == proto.PhaseStarting:
		h.startWaiters = append(h.startWaiters, then)
		return
	}
	if h.client != nil { // a failed writer whose cleanup is still pending
		if err := h.stop(); err != nil {
			then(err)
			return
		}
	}
	if h.logicalID != "" && h.state.ID != "" {
		v, m, err := h.s.fileMember(h.s.ctx, h.file, false)
		if err == nil && (v.ID != h.logicalID || m.Key.ID != h.state.ID) {
			err = logicalUnavailable("unverified_identity")
		}
		if err != nil {
			then(err)
			return
		}
	}
	if h.state.ID != "" && h.selected == nil && !h.saved() {
		// Pi of a never-saved session stopped before writing anything; the
		// next one creates the file afresh with an id of its own.
		h.state.ID = ""
	}
	h.startWaiters = append(h.startWaiters, then)
	h.phase = proto.PhaseStarting
	h.failure, h.owner = "", ""
	h.publish()
	_, err := h.s.sessionPath(h.file, h.state.ID == "")
	if err == nil {
		h.client, h.selected, err = pirpc.Start(h.s.cfg.Pi, h.state.Cwd, h.s.cfg.AgentDir, h.file, h.state.ID, h.s.cfg.PiArgs, h.selected)
	}
	if err != nil {
		var busy *rpc.SessionBusyError
		if errors.As(err, &busy) {
			h.phase = proto.PhaseCold
			h.owner = ownerOf(busy.Status)
			h.failure = err.Error()
			h.publish()
			h.finishStart(err)
		} else {
			h.failed(err)
		}
		return
	}
	if c := h.creation; c != nil {
		// The lease has now created and selected the empty inode, but Pi has
		// not returned get_state. Also quarantine it under a renamed locator.
		if h.selected == nil || h.selected.Size() != 0 || !pi.SingleLink(h.selected) {
			h.failed(logicalUnavailable("unverified_identity"))
			return
		}
		if err := h.s.index.RecordCreateLease(h.s.ctx, c.op, c.rel, pi.InodeTag(h.selected)); err != nil {
			h.failed(err)
			return
		}
	}
	h.routes.epoch++ // even an initially unselected Pi writer is a distinct generation
	h.batches = h.client.EventBatches()
	h.startQuery(h.client, time.Now().Add(startTimeout), 1, false)
}

func ownerOf(s rpc.SessionStatus) string {
	if s.Uncertain {
		return fmt.Sprintf("unconfirmed writer (recorded PID %d): %s", s.OwnerPID, s.Reason)
	}
	return fmt.Sprintf("PID %d: %s", s.OwnerPID, s.Reason)
}

func (h *handle) finishStart(err error) {
	waiters := h.startWaiters
	h.startWaiters = nil
	for _, fn := range waiters {
		fn(err)
	}
}

type snapshotResult struct {
	prepared *session.PreparedSnapshot
	err      error
}

func querySnapshot(ctx context.Context, c *rpc.Client, file, id string, prep session.SnapshotPreparation, metadataOnly bool) snapshotResult {
	prepared, err := pirpc.QuerySnapshot(ctx, c, file, id, prep, metadataOnly)
	return snapshotResult{prepared: prepared, err: err}
}

// The size limit belongs to the writer, even if newer events overtook this
// snapshot. Only the current client may disable further display history calls.
func (h *handle) observePiHistoryLimit(p *session.PreparedSnapshot) {
	if !p.HasEntries() && !h.skipEntries {
		h.skipEntries = true
		h.emit(proto.EventSessionNotify, proto.Notify{Session: h.id, Level: "warning", Message: rpc.ErrFrameTooLarge.Error() + "; full history refresh disabled for this Pi process. Existing history and live updates may be incomplete."})
	}
}

func (h *handle) applyStartSnapshot(fresh session.State, id string, p *session.PreparedSnapshot) {
	// Only reuse a preview authenticated by the same get_state identity.
	if p.HasEntries() || id == "" || h.state.ID != id || h.state.File != h.file {
		h.state = fresh
	}
	h.state.ApplySnapshot(p)
}

// fastDone: the writer's Codex mode was already prepared by an earlier
// attempt; a persistent save is never repeated because of a stale snapshot.
func (h *handle) startQuery(c *rpc.Client, deadline time.Time, attempt int, fastDone bool) {
	rev, file, id, cwd := h.rev, h.file, h.state.ID, h.state.Cwd
	metadataOnly := h.skipEntries
	h.ops.Go(func() {
		ctx, cancel := context.WithDeadline(h.s.ctx, deadline)
		defer cancel()
		fresh := session.State{Cwd: cwd}
		fresh.SetExtensionProjection(&sessionview.State{})
		r := querySnapshot(ctx, c, file, id, fresh.SnapshotPreparation(), metadataOnly)
		var primeErr error
		var snap fastSnapshot
		var fast fastResult
		if r.err == nil {
			// Register pi-ui's activity barrier before any prompt can start.
			// Unknown background activity must never become an automatic stop.
			if _, primeErr = pirpc.BridgeIdle(ctx, c); primeErr != nil && pirpc.BridgeAbsent(primeErr) {
				primeErr = nil
			}
			// Run at the daemon's Codex mode before the first prompt. A missing
			// capability is no error; a failure leaves the writer usable but
			// unprepared, and prompts retry the preparation first.
			if !fastDone {
				snap = h.s.fast.capture()
				fast = prepareFast(ctx, h.s.fast, c, snap)
			}
		}
		h.post(func() {
			if c != h.client || h.phase != proto.PhaseStarting {
				return // stopped or failed meanwhile; waiters were released there
			}
			if r.err != nil {
				h.failed(r.err)
				return
			}
			if !fastDone {
				fastDone = true
				if err := h.fastCommit(c, snap, fast); err != nil {
					h.notify(err)
				}
			}
			h.observePiHistoryLimit(r.prepared)
			stale := rev != h.rev
			if stale && attempt < startAttempts && time.Now().Before(deadline) {
				h.startQuery(c, deadline, attempt+1, fastDone)
				return
			}
			h.applyStartSnapshot(fresh, id, r.prepared)
			if err := h.confirmCreation(); err != nil {
				h.failed(err)
				return
			}
			if primeErr != nil {
				h.barrierErr = primeErr
				h.failure = "automatic release disabled: " + primeErr.Error()
				h.notify(primeErr)
			}
			h.phase = proto.PhaseLive
			if err := h.checkAppliedPi(r.prepared); err != nil {
				h.failed(err)
				return
			}
			h.touch()
			h.publish()
			if stale {
				h.requestRefresh(nil)
			}
			h.fastSync() // the daemon's level may have moved while starting
			h.finishStart(nil)
		})
	})
}

func (h *handle) runActive() bool { return h.state.Busy || h.pendingRun || h.state.Compacting }

// requestRefresh reloads state, history and statistics without blocking the
// actor. after (optional) runs once a refresh started after this call ended.
func (h *handle) requestRefresh(after func()) {
	if h.client == nil || h.phase != proto.PhaseLive {
		if after != nil {
			after()
		}
		return
	}
	if after != nil {
		h.refreshAfter = append(h.refreshAfter, refreshWaiter{seq: h.refreshSeq + 1, fn: after})
	}
	if h.refreshing != 0 {
		h.refreshAgain = true
		return
	}
	h.startRefresh()
}

func (h *handle) startRefresh() {
	h.refreshSeq++
	h.refreshing, h.refreshAgain = h.refreshSeq, false
	seq, c, rev, file, id := h.refreshSeq, h.client, h.rev, h.file, h.state.ID
	prep, metadataOnly := h.state.SnapshotPreparation(), h.skipEntries
	h.goWithTimeout(h.s.ctx, refreshTimeout, func(ctx context.Context) {
		r := querySnapshot(ctx, c, file, id, prep, metadataOnly)
		h.post(func() { h.finishRefresh(seq, c, rev, r) })
	})
}

func (h *handle) finishRefresh(seq uint64, c *rpc.Client, rev uint64, r snapshotResult) {
	if h.refreshing != seq || c != h.client {
		return // resetLive already released this refresh's waiters
	}
	h.refreshing = 0
	if r.err == nil {
		h.observePiHistoryLimit(r.prepared)
	}
	if r.err == nil && (h.routes.legacySetting || h.routes.sending != nil) {
		h.routes.piObservation = piObservation{}
		provider, model, thinking, ok := r.prepared.LiveSettings()
		if ok {
			h.routes.piObservation = piObservation{seq, provider, model, thinking}
		}
	}
	var identity *pirpc.IdentityError
	switch {
	case errors.As(r.err, &identity):
		// The writer lock no longer describes what Pi writes. Stop accepting
		// commands for it at once; the next write restarts from disk.
		h.failed(r.err)
		return
	case r.err != nil:
		h.notify(r.err)
	case rev == h.rev:
		h.state.ApplySnapshot(r.prepared)
		h.routes.lastVerified = seq
		if err := h.checkAppliedPi(r.prepared); err != nil {
			h.failed(err)
			return
		}
		if err := h.confirmCreation(); err != nil {
			h.failed(err)
			return
		}
		h.publish()
	default:
		// Events overtook the query. During a run, keep consuming them; the
		// settled event requests the final refresh.
		h.refreshAgain = true
	}
	h.flushRefreshWaiters(seq)
	if h.refreshAgain && (len(h.refreshAfter) > 0 || !h.runActive()) {
		h.startRefresh()
	}
}

func (h *handle) flushRefreshWaiters(seq uint64) {
	var keep []refreshWaiter
	var run []func()
	for _, w := range h.refreshAfter {
		if w.seq <= seq {
			run = append(run, w.fn)
		} else {
			keep = append(keep, w)
		}
	}
	h.refreshAfter = keep
	for _, fn := range run {
		fn()
	}
}

// mayClose calls then(nil) when the handle may be stopped without losing work.
func (h *handle) mayClose(force bool, then func(error)) {
	// A normal close can race Pi's first append and the final refresh. Ask
	// the same live process for fresh identity before releasing its lease;
	// never claim its file from stale state at Close or after process exit.
	if !force && h.creation != nil && h.phase == proto.PhaseLive && !h.busy() {
		c := h.client
		h.requestRefresh(func() {
			if h.client != c {
				then(logicalUnavailable("identity_pending"))
				return
			}
			h.mayCloseChecked(false, then)
		})
		return
	}
	h.mayCloseChecked(force, then)
}

func (h *handle) mayCloseChecked(force bool, then func(error)) {
	switch {
	case h.routes.piClosing != nil:
		then(logicalUnavailable("binding_closing"))
	case force:
		then(nil)
	case h.busy():
		then(problem(proto.CodeBusy, "session has pending work"))
	case h.barrierErr != nil && h.phase == proto.PhaseLive:
		then(problem(proto.CodeBusy, "background activity unconfirmed: "+h.barrierErr.Error()))
	case h.client == nil || h.phase != proto.PhaseLive:
		then(nil)
	default:
		h.checkPiIdle(then)
	}
}

func (h *handle) checkPiIdle(then func(error)) {
	c, epoch := h.client, h.routes.epoch
	h.inflight++ // busy, and never reclaimed, while the check runs
	h.ops.Go(func() {
		ok, err := h.confirmIdle(c)
		if !h.post(func() {
			h.inflight--
			switch {
			case c != h.client || epoch != h.routes.epoch || h.phase != proto.PhaseLive || h.routes.piClosing != nil:
				// Nil would let the caller stop a generation it no longer owns.
				then(logicalUnavailable("stale_binding"))
			case err != nil:
				then(problem(proto.CodeBusy, "cannot confirm session is idle: "+err.Error()))
			case !ok || h.busy() || !h.drainBeforeStop():
				then(problem(proto.CodeBusy, "session has background activity"))
			default:
				then(nil)
			}
		}) {
			then(problem(proto.CodeShuttingDown, "session closed"))
		}
	})
}

// contextStats mirrors pi-goui: after each turn only the context usage is
// queried. One query per client is in flight; triggers meanwhile coalesce
// into one follow-up. epoch rejects answers overtaken by an authoritative
// boundary (compaction, run start/settle) whose own refresh may land first.
type contextStats struct {
	client  *rpc.Client
	pending bool
	epoch   uint64
}

func (h *handle) contextStatsEvent(e pirpc.Event) {
	if e.InvalidateStats {
		h.ctxStats.epoch++
		if !e.RequestStats {
			h.ctxStats.pending = false
		}
	}
	if e.RequestStats {
		h.requestContextStats()
	}
}

func (h *handle) requestContextStats() {
	if h.client == nil || h.phase != proto.PhaseLive {
		return
	}
	if h.ctxStats.client == h.client {
		h.ctxStats.pending = true
		return
	}
	h.ctxStats.client, h.ctxStats.pending = h.client, false
	c, epoch, id := h.client, h.ctxStats.epoch, h.state.ID
	h.goWithTimeout(h.s.ctx, 15*time.Second, func(ctx context.Context) {
		raw, err := pirpc.Stats(ctx, c)
		h.post(func() { h.applyContextStats(c, epoch, id, raw, err) })
	})
}

func (h *handle) applyContextStats(c *rpc.Client, epoch uint64, id string, raw json.RawMessage, err error) {
	if h.ctxStats.client != c {
		return // a replaced client's query no longer owns the slot
	}
	h.ctxStats.client = nil
	if h.client != c || h.phase != proto.PhaseLive {
		h.ctxStats.pending = false
		return
	}
	if err == nil && epoch == h.ctxStats.epoch && h.state.ID == id && len(raw) > 0 && pirpc.ApplyContextStats(&h.state.Stats, raw) {
		h.publish()
	}
	if h.ctxStats.pending {
		h.requestContextStats()
	}
}

// requestGit refreshes Meta.Git outside the actor; only a change publishes.
func (h *handle) requestGit() {
	cwd := h.state.Cwd
	if !filepath.IsAbs(cwd) || h.s.ctx == nil {
		return
	}
	h.gitAsked++
	seq := h.gitAsked
	h.s.gitStatusFor(cwd, false, func(g *view.GitStatus) {
		// Never make the shared query wait for this actor (e.g. while it
		// waits for a stopping Pi). post gives up once the handle is gone.
		go h.post(func() {
			// A later request never receives an older status: ignore
			// answers that arrive after a newer one was applied.
			if seq <= h.gitSeen || h.state.Cwd != cwd {
				return
			}
			h.gitSeen = seq
			if !reflect.DeepEqual(h.git, g) {
				h.git = g
				h.publish()
			}
		})
	})
}

// probeOwner re-checks a writer-less handle's lock owner without starting Pi.
// A probe error is unknown: it neither sets nor clears the owner.
func (h *handle) probeOwner() {
	if h.client != nil || h.phase == proto.PhaseStarting || h.state.ID == "" {
		return
	}
	file := h.file
	h.ops.Go(func() {
		status, err := rpc.ProbeSession(h.s.cfg.AgentDir, file)
		h.post(func() {
			if err != nil || h.client != nil || h.phase == proto.PhaseStarting {
				return
			}
			h.setOwner(status)
			h.publish()
		})
	})
}

func (h *handle) setOwner(status rpc.SessionStatus) {
	if status.Busy {
		h.owner = ownerOf(status)
		return
	}
	if h.owner != "" && h.phase == proto.PhaseCold {
		h.failure = "" // it described the earlier contention
	}
	h.owner = ""
}
