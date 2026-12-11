package daemon

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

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
	s                             *Server
	id, file                      string
	jobs                          chan func()
	done                          chan struct{}
	state                         session.State
	client                        *rpc.Client
	batches                       <-chan []rpc.Event
	phase                         proto.Phase
	failure, owner                string
	barrierErr                    error                       // a bridge that wasn't primed before work can't prove deferred work ended
	selected                      os.FileInfo                 // opened inode, checked again under the writer lease
	projected                     []session.Item              // immutable native projection underlying snapshot.Items
	subs                          map[*peer]*transcriptWindow // nil value: legacy full subscription
	itemSizes                     map[int]int                 // encoded sizes of items measured for window subscribers
	snapshot                      proto.Snapshot
	working                       rpc.WorkingState
	dialogs                       []proto.Dialog
	statuses                      map[string]string
	widgets                       []proto.Widget
	inflight                      int
	retired, pendingRun, checking bool
	created                       bool // made by session.new: an empty file is discarded, not left behind
	settled                       uint64
	last                          time.Time
	modified                      int64
	ops                           sync.WaitGroup
	lastWrite                     <-chan struct{}

	rev          uint64        // counts applied non-UI events; snapshot queries must not be overtaken
	startWaiters []func(error) // requests waiting for PhaseStarting to end
	refreshSeq   uint64        // last started snapshot refresh
	refreshing   uint64        // sequence of the refresh in flight, zero when none
	refreshAgain bool          // a refresh was requested or overtaken while one was in flight
	refreshAfter []refreshWaiter
	ctxStats     contextStats
	git          *view.GitStatus
	gitAsked     uint64 // requestGit sequence
	gitSeen      uint64 // sequence of the applied git status
	fast         handleFast
	transcripts  map[string]*transcriptEntry // Worker recordings by descriptor id (worker_transcript.go)
}

type refreshWaiter struct {
	seq uint64 // runs once the refresh with this sequence (or a later one) finished
	fn  func()
}

func newHandle(s *Server, file, cwd string) *handle {
	h := &handle{s: s, id: rand.Text(), file: file, jobs: make(chan func()), done: make(chan struct{}), phase: proto.PhaseCold, subs: map[*peer]*transcriptWindow{}, last: time.Now(), modified: time.Now().UnixMilli()}
	h.snapshot.Items = []view.Item{}
	h.state.Cwd = cwd
	h.state.SetExtensionProjection(&sessionview.State{})
	// Worker subtask usage joins the working line; every run (Reset on
	// agent_start, Dismiss) gets a fresh tracker.
	h.working.NewExtensions = func() rpc.WorkingUsageObserver { return &worker.RunUsage{} }
	h.working.Extensions = h.working.NewExtensions()
	return h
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
	h.state.ID, h.state.File, h.state.Cwd = hdr.ID, h.file, hdr.Cwd
	// Model and thinking come from history; display hints fill the rest, the
	// same values models.preview{file} reports. Pi replaces them once live.
	readPreviewConfig(h.s.cfg.AgentDir, h.state.Cwd).apply(&h.state)
	if st, err := os.Stat(h.file); err == nil {
		h.selected = st
		h.modified = st.ModTime().UnixMilli()
	}
	return nil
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
	for _, d := range h.dialogs {
		if d.TimeoutMS > 0 {
			t := time.UnixMilli(d.Created + int64(d.TimeoutMS))
			if at.IsZero() || t.Before(at) {
				at = t
			}
		}
	}
	if h.idleCandidate() {
		t := h.last.Add(h.s.cfg.IdleTimeout)
		if at.IsZero() || t.Before(at) {
			at = t
		}
	}
	if h.coldCandidate() {
		t := h.last.Add(h.s.cfg.ColdGrace)
		if at.IsZero() || t.Before(at) {
			at = t
		}
	}
	for _, e := range h.transcripts {
		if t := e.used.Add(workerTranscriptIdle); !e.reading && (at.IsZero() || t.Before(at)) {
			at = t
		}
	}
	return at
}

// coldCandidate: a read-only view of a file that no connection watches. It
// outlives its last subscriber only by ColdGrace (open-to-subscribe gap,
// reconnects); later requests get not_found and clients re-open by file.
func (h *handle) coldCandidate() bool {
	return h.client == nil && !running(h.phase) && len(h.subs) == 0 && len(h.startWaiters) == 0
}

// saved reports whether the session file exists on disk.
func (h *handle) saved() bool {
	_, err := os.Lstat(h.file)
	return err == nil
}

// lastLeft runs when a connection explicitly unsubscribed and none is left.
// A read-only view goes at once. An idle running session stops once its
// idleness is confirmed; a busy one keeps running and the idle timeout
// reclaims it after it settles. A dropped connection never gets here.
func (h *handle) lastLeft() {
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
// startup). Only the very file this handle created is removed, under the
// session lease, and only while no writer runs. It reports whether the file
// is gone.
func (h *handle) discardEmpty() bool {
	if !h.created || h.client != nil {
		return false
	}
	st, err := os.Lstat(h.file)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > emptySessionLimit || hasConversation(h.file) {
		return false
	}
	if st.Size() == 0 {
		// Pi never initialized it; it has no native id to check.
		if h.selected != nil && os.SameFile(st, h.selected) && os.Remove(h.file) == nil {
			h.s.changed()
			return true
		}
		return false
	}
	identity, err := session.CaptureMutationIdentity(h.file)
	if err == nil {
		identity, err = h.selectedIdentity(identity)
	}
	if err == nil {
		err = h.s.mutateFile(h.file, h.state.ID, identity, false, "")
	}
	if err != nil {
		return false
	}
	h.s.changed()
	return true
}

// A header plus settings entries is small; anything larger is kept untouched.
const emptySessionLimit = 256 << 10

// hasConversation reports whether a session log holds a user or assistant
// message (Pi's own rule for when a session is worth a file). Unreadable or
// malformed content counts as a conversation, so it is never removed.
func hasConversation(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return true
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var e struct {
			Type    string
			Message *struct{ Role string }
		}
		if json.Unmarshal([]byte(line), &e) != nil || e.Type == "" {
			return true
		}
		if e.Type == "message" {
			if e.Message == nil || e.Message.Role == "user" || e.Message.Role == "assistant" {
				return true
			}
		}
	}
	return false
}
func (h *handle) busy() bool {
	return h.pendingRun || h.state.Busy || h.state.Compacting || len(h.state.Steering)+len(h.state.FollowUp)+len(h.dialogs)+len(h.fast.waiters)+h.inflight > 0
}
func (h *handle) idleCandidate() bool {
	return h.s.cfg.IdleTimeout > 0 && h.barrierErr == nil && h.phase == proto.PhaseLive && len(h.subs) == 0 && !h.busy() && !h.checking
}
func (h *handle) expire() {
	now := time.Now()
	h.pruneTranscripts(now)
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
func bridgeIdle(ctx context.Context, c *rpc.Client) (bool, error) {
	raw, err := c.CallExtension(ctx, "session.activity", nil)
	if err == nil {
		var v struct {
			Version int
			Idle    *bool
			Reasons []string
		}
		if json.Unmarshal(raw, &v) != nil || v.Version != 1 || v.Idle == nil || v.Reasons == nil || len(v.Reasons) > 64 || *v.Idle != (len(v.Reasons) == 0) {
			return false, errors.New("invalid activity response")
		}
		for _, r := range v.Reasons {
			if strings.TrimSpace(r) == "" || len(r) > 2048 {
				return false, errors.New("invalid activity reason")
			}
		}
		return *v.Idle, nil
	}
	return false, err
}
func bridgeAbsent(err error) bool {
	var remote *rpc.ExtensionError
	return !errors.As(err, &remote) && errors.Is(err, rpc.ErrExtensionUnavailable)
}
func (h *handle) confirmIdle(c *rpc.Client) (bool, error) {
	ctx, cancel := context.WithTimeout(h.s.ctx, 10*time.Second)
	defer cancel()
	ok, err := bridgeIdle(ctx, c)
	if !bridgeAbsent(err) {
		return ok, err
	}
	raw, err := c.Call(ctx, map[string]any{"type": "get_state"})
	if err != nil {
		return false, err
	}
	var v struct {
		IsStreaming, IsCompacting *bool
		PendingMessageCount       *int
	}
	if json.Unmarshal(raw, &v) != nil || v.IsStreaming == nil || v.IsCompacting == nil || v.PendingMessageCount == nil || *v.PendingMessageCount < 0 {
		return false, errors.New("native idle state unconfirmed")
	}
	return !*v.IsStreaming && !*v.IsCompacting && *v.PendingMessageCount == 0, nil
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
	if h.retired {
		return
	}
	h.discardEmpty()
	h.transcripts = nil
	h.emit(proto.EventSessionClosed, proto.SessionClosed{Session: h.id, Reason: why})
	h.s.remove(h)
	h.retired = true
}
func (h *handle) resetLive() {
	// Late results of the old client are ignored by their client check. Release
	// commands awaiting its refresh now: their acknowledgements are settled.
	h.refreshing, h.refreshAgain = 0, false
	h.flushRefreshWaiters(^uint64(0))
	h.ctxStats.client, h.ctxStats.pending = nil, false
	h.fastReset(problem(proto.CodeUnknown, "Pi stopped before the command was sent; not sent"))
	h.batches = nil
	h.lastWrite = nil
	h.transcripts = nil // recordings are read through this Pi only
	h.barrierErr = nil
	h.dialogs = nil
	h.statuses = nil
	h.widgets = nil
	h.pendingRun = false
	h.checking = false
	if h.working.Active {
		h.working.Dismiss()
	} // retain settled statistics across idle reclamation
	h.state.Busy = false
	h.state.Compacting = false
	h.state.Steering = nil
	h.state.FollowUp = nil
}
func (h *handle) stop() error {
	if h.client == nil {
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
	return err
}
func (h *handle) closeWriter() error {
	err := h.client.Close()
	if !h.client.CleanupPending() {
		h.client = nil
	}
	// Bind subsequent starts to the same append-only history after Pi flushes.
	if st, e := os.Lstat(h.file); e == nil && h.selected != nil && os.SameFile(st, h.selected) && st.Size() >= h.selected.Size() {
		h.selected = st
	}
	return err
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
}
