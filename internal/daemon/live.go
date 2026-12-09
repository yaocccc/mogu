package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"time"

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

// errIdentity means Pi reports a different session than the one whose writer
// lock this handle holds. It is never treated like an ordinary refresh error.
type errIdentity struct{ reason string }

func (e *errIdentity) Error() string { return "unexpected Pi session identity: " + e.reason }

// ensureLive calls then once the handle is live or starting failed. Only
// spawning Pi happens on the actor; the initial queries run outside it.
func (h *handle) ensureLive(then func(error)) {
	switch h.phase {
	case proto.PhaseLive:
		then(nil)
		return
	case proto.PhaseStarting:
		h.startWaiters = append(h.startWaiters, then)
		return
	}
	if h.client != nil { // a failed writer whose cleanup is still pending
		if err := h.stop(); err != nil {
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
		h.client, err = rpc.Start(rpc.Config{Bin: h.s.cfg.Pi, Cwd: h.state.Cwd, AgentDir: h.s.cfg.AgentDir, SessionFile: h.file, Args: h.s.cfg.PiArgs, ResumeThinking: func(file string) (string, error) {
			st, e := os.Lstat(file)
			if e != nil {
				return "", e
			}
			if h.selected != nil && (!os.SameFile(h.selected, st) || st.Size() < h.selected.Size()) {
				return "", errors.New("selected session file replaced or truncated")
			}
			if h.state.ID != "" && st.Size() > 0 {
				if _, e = session.ReadHeader(file, h.state.ID); e != nil {
					return "", e
				}
			}
			h.selected = st
			return session.BlankSessionThinking(file)
		}})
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
	h.batches = h.client.EventBatches()
	h.startQuery(h.client, time.Now().Add(startTimeout), 1, false)
}

func ownerOf(s rpc.SessionStatus) string {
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

// querySnapshot runs outside the actor. expectID is the native id the handle
// is bound to; empty accepts the id of a session Pi has just created.
func querySnapshot(ctx context.Context, c *rpc.Client, file, expectID string, prep session.SnapshotPreparation) snapshotResult {
	get := func(typ string) (json.RawMessage, error) { return c.Call(ctx, map[string]any{"type": typ}) }
	st, err := get("get_state")
	if err != nil {
		return snapshotResult{err: err}
	}
	var check struct{ SessionID, SessionFile string }
	if json.Unmarshal(st, &check) != nil || check.SessionID == "" {
		return snapshotResult{err: &errIdentity{"missing session id"}}
	}
	if check.SessionFile != file {
		return snapshotResult{err: &errIdentity{"Pi switched to another session file"}}
	}
	if expectID != "" && check.SessionID != expectID {
		return snapshotResult{err: &errIdentity{"session id changed"}}
	}
	en, err := get("get_entries")
	if err != nil {
		return snapshotResult{err: err}
	}
	stats, err := get("get_session_stats")
	if err != nil {
		return snapshotResult{err: err}
	}
	p, err := prep.Prepare(st, en, stats)
	return snapshotResult{prepared: p, err: err}
}

// fastDone: the writer's Codex mode was already prepared by an earlier
// attempt; a persistent save is never repeated because of a stale snapshot.
func (h *handle) startQuery(c *rpc.Client, deadline time.Time, attempt int, fastDone bool) {
	rev, file, id, cwd := h.rev, h.file, h.state.ID, h.state.Cwd
	h.ops.Go(func() {
		ctx, cancel := context.WithDeadline(h.s.ctx, deadline)
		defer cancel()
		fresh := session.State{Cwd: cwd}
		fresh.SetExtensionProjection(&sessionview.State{})
		r := querySnapshot(ctx, c, file, id, fresh.SnapshotPreparation())
		var primeErr error
		var snap fastSnapshot
		var fast fastResult
		if r.err == nil {
			// Register pi-ui's activity barrier before any prompt can start.
			// Unknown background activity must never become an automatic stop.
			if _, primeErr = bridgeIdle(ctx, c); primeErr != nil && bridgeAbsent(primeErr) {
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
			stale := rev != h.rev
			if stale && attempt < startAttempts && time.Now().Before(deadline) {
				h.startQuery(c, deadline, attempt+1, fastDone)
				return
			}
			fresh.ApplySnapshot(r.prepared)
			h.state = fresh
			if primeErr != nil {
				h.barrierErr = primeErr
				h.failure = "automatic release disabled: " + primeErr.Error()
				h.notify(primeErr)
			}
			h.phase = proto.PhaseLive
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
	prep := h.state.SnapshotPreparation()
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(h.s.ctx, refreshTimeout)
		defer cancel()
		r := querySnapshot(ctx, c, file, id, prep)
		h.post(func() { h.finishRefresh(seq, c, rev, r) })
	})
}

func (h *handle) finishRefresh(seq uint64, c *rpc.Client, rev uint64, r snapshotResult) {
	if h.refreshing != seq || c != h.client {
		return // resetLive already released this refresh's waiters
	}
	h.refreshing = 0
	var identity *errIdentity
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
	if force {
		then(nil)
		return
	}
	if h.busy() {
		then(problem(proto.CodeBusy, "session has pending work"))
		return
	}
	if h.barrierErr != nil && h.phase == proto.PhaseLive {
		then(problem(proto.CodeBusy, "background activity unconfirmed: "+h.barrierErr.Error()))
		return
	}
	if h.client == nil || h.phase != proto.PhaseLive {
		then(nil)
		return
	}
	c := h.client
	h.inflight++ // busy, and never reclaimed, while the check runs
	h.ops.Go(func() {
		ok, err := h.confirmIdle(c)
		if !h.post(func() {
			h.inflight--
			switch {
			case c != h.client || h.phase != proto.PhaseLive:
				then(nil) // the writer already stopped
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

func (h *handle) contextStatsEvent(typ string) {
	switch typ {
	case "turn_end":
		h.requestContextStats()
	case "compaction_end":
		h.ctxStats.epoch++
		h.requestContextStats()
	case "agent_start", "agent_settled", "compaction_start":
		h.ctxStats.epoch++
		h.ctxStats.pending = false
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
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(h.s.ctx, 15*time.Second)
		defer cancel()
		raw, err := c.Call(ctx, map[string]any{"type": "get_session_stats"})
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
	if err == nil && epoch == h.ctxStats.epoch && h.state.ID == id && len(raw) > 0 {
		var usage struct {
			ContextUsage *struct {
				Tokens        *int
				Percent       *float64
				ContextWindow int
			}
		}
		// Absent usage is unknown, not zero; an explicit null token count is
		// Pi's own "unknown until the next response" and is kept as such.
		if json.Unmarshal(raw, &usage) == nil && usage.ContextUsage != nil {
			s := &h.state.Stats
			s.ContextTokens, s.ContextPercent = usage.ContextUsage.Tokens, usage.ContextUsage.Percent
			if usage.ContextUsage.ContextWindow > 0 {
				s.ContextWindow = usage.ContextUsage.ContextWindow
			}
			h.publish()
		}
	}
	if h.ctxStats.pending {
		h.requestContextStats()
	}
}

// requestGit refreshes Meta.Git outside the actor; only a change publishes.
func (h *handle) requestGit() {
	cwd := h.state.Cwd
	if cwd == "" || h.s.ctx == nil {
		return
	}
	h.gitAsked++
	seq := h.gitAsked
	h.s.gitStatus(cwd, func(g *view.GitStatus) {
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
