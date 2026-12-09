package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/extensions/codexfast"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
)

// Codex Fast mode, ported from pi-goui extensions/hostui (instance_mode.go,
// codex_fast.go). pi-goui keeps one desired level per TUI instance; here the
// daemon is that instance, so every client of one mogud shares one level.
// The optional codex-fast extension inside each Pi owns validation and
// persistence: the daemon only reads the startup default and calls
// codex-fast.get/apply/set through the pi-ui bridge. A Pi without the
// capability runs normally and reports no mode.

// codexFastLevels are labels for display, never persistence rules.
var codexFastLevels = []string{"normal", "fast", "ultrafast"}

var fastTimeout = 10 * time.Second

// fastMode is the daemon's desired level. Lock order: mu before Server.mu.
type fastMode struct {
	s          *Server
	mu         sync.Mutex
	level      string
	revision   uint64
	startupErr error
	unsaved    bool // chosen without a writer; the next writer saves it
	// saving: one persistent codex-fast.set is in flight (an explicit
	// fast.set or a writer saving an unsaved level). At most one exists per
	// daemon, so saves never race each other on disk; a fast.set meanwhile
	// fails with CodeBusy and writers that start meanwhile only apply.
	saving  bool
	shown   proto.FastState
	writers map[*handle]bool // writers that have the capability at the current level
}

type fastSnapshot struct {
	level      string
	revision   uint64
	startupErr error
	save       bool // this preparation holds the save slot (fastMode.saving)
}

func newFastMode(s *Server) *fastMode {
	m := &fastMode{s: s, revision: 1, writers: map[*handle]bool{}}
	m.level, m.startupErr = readStartupLevel(s.cfg.AgentDir)
	m.shown = m.stateLocked()
	return m
}

// readStartupLevel is the public read-only startup contract of codex-fast.json
// (pi-goui instance_mode.go): missing means normal; legacy booleans map to a
// level; anything else is unknown and never invents a level.
func readStartupLevel(agentDir string) (string, error) {
	if agentDir == "" {
		return "", errors.New("missing agent directory")
	}
	path := filepath.Join(agentDir, "codex-fast.json")
	st, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "normal", nil
	}
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() || st.Size() > 4096 {
		return "", errors.New("invalid Codex startup configuration")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return "", err
	}
	var cfg struct {
		Level           json.RawMessage
		Fast, Ultrafast *bool
	}
	if err = json.Unmarshal(raw, &cfg); err != nil {
		return "", err
	}
	if cfg.Level != nil {
		var level string
		if json.Unmarshal(cfg.Level, &level) == nil && slices.Contains(codexFastLevels, level) {
			return level, nil
		}
	} else if cfg.Fast != nil || cfg.Ultrafast != nil {
		if cfg.Ultrafast != nil && *cfg.Ultrafast {
			return "ultrafast", nil
		}
		if cfg.Fast != nil && *cfg.Fast {
			return "fast", nil
		}
		return "normal", nil
	}
	return "", errors.New("unknown Codex startup configuration")
}

func (m *fastMode) stateLocked() proto.FastState {
	if m.level == "" {
		return proto.FastState{}
	}
	return proto.FastState{Level: m.level, Levels: slices.Clone(codexFastLevels)}
}

// capture returns the inputs of one writer preparation. Unlike pi-goui, an
// unreadable startup default is read again, so fixing the file recovers
// without restarting the daemon.
func (m *fastMode) capture() fastSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.startupErr != nil {
		if level, err := readStartupLevel(m.s.cfg.AgentDir); err == nil {
			m.level, m.startupErr = level, nil
			m.revision++
			m.changedLocked(true)
		} else {
			m.startupErr = err
		}
	}
	snap := fastSnapshot{level: m.level, revision: m.revision, startupErr: m.startupErr}
	// Only one writer saves an unsaved level; the others restore it with
	// apply. The slot is released by prepareFast (endSave).
	if m.unsaved && !m.saving && m.startupErr == nil {
		snap.save, m.saving = true, true
	}
	return snap
}

// endSave releases the save slot. done: the save took effect or its outcome
// is unknown; either way it is never sent again for this revision.
func (m *fastMode) endSave(revision uint64, done bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saving = false
	if done && m.revision == revision {
		m.unsaved = false
	}
}

func (m *fastMode) current() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.revision
}

// changedLocked broadcasts fast.changed when the shown state changed and,
// after a new revision, asks every primed writer to adopt it.
func (m *fastMode) changedLocked(revised bool) {
	if st := m.stateLocked(); !reflect.DeepEqual(st, m.shown) {
		m.shown = st
		m.s.mu.Lock()
		m.s.broadcastLocked(event(proto.EventFastChanged, st))
		m.s.mu.Unlock()
	}
	if !revised {
		return
	}
	m.s.mu.Lock()
	hs := make([]*handle, 0, len(m.s.handles))
	for _, h := range m.s.handles {
		hs = append(hs, h)
	}
	m.s.mu.Unlock()
	for _, h := range hs {
		// Never make the caller (possibly another actor) wait for this one.
		go h.post(h.fastSync)
	}
}

// savedLocked records a level the extension persisted (pi-goui saved).
func (m *fastMode) savedLocked(level string) {
	if !slices.Contains(codexFastLevels, level) {
		return
	}
	revised := m.level != level
	if revised {
		m.level, m.startupErr = level, nil
		m.revision++
	}
	m.unsaved = false
	m.changedLocked(revised)
}

// chooseLocked changes only the daemon's memory when no writer can save the
// level; the next writer saves it (pi-goui choose).
func (m *fastMode) chooseLocked(level string) error {
	if m.level == "" {
		if m.startupErr != nil {
			return problem(proto.CodeBackend, "read Codex startup default: "+m.startupErr.Error())
		}
		return problem(proto.CodeBackend, "Codex startup default unknown")
	}
	if m.level == level {
		return nil
	}
	m.level, m.unsaved = level, true
	m.revision++
	m.changedLocked(true)
	return nil
}

func (m *fastMode) register(h *handle, capable bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if capable {
		m.writers[h] = true
	} else {
		delete(m.writers, h)
	}
}

// reply answers fast.get under mu, so a later fast.changed cannot be
// overtaken by an older reply on the same connection.
func (m *fastMode) reply(p *peer, id uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p.reply(id, m.stateLocked(), nil)
}

// set saves level through one writer that has the capability (the others
// restore it with apply when they adopt the new revision). Without such a
// writer the level is only chosen. It holds the daemon's save slot until the
// outcome is known, so a concurrent fast.set fails with CodeBusy instead of
// racing it on disk. Runs off the connection's dispatcher.
func (m *fastMode) set(p *peer, id uint64, level string) {
	m.mu.Lock()
	if m.saving {
		m.mu.Unlock()
		p.reply(id, nil, problem(proto.CodeBusy, "another Codex mode change is in progress; try again"))
		return
	}
	m.saving = true
	candidates := make([]*handle, 0, len(m.writers))
	for h := range m.writers {
		candidates = append(candidates, h)
	}
	m.mu.Unlock()
	go func() {
		for _, h := range candidates {
			// Only a writer that did not take the request is skipped: once one
			// has sent it, its outcome is final and no other writer resends it.
			if h.trySet(p, id, level) {
				return // the writer releases the slot and replies
			}
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		m.saving = false
		if err := m.chooseLocked(level); err != nil {
			p.reply(id, nil, err)
			return
		}
		p.reply(id, m.stateLocked(), nil)
	}()
}

// trySet hands a save to h's actor; false means nothing was sent.
func (h *handle) trySet(p *peer, id uint64, level string) bool {
	accepted := make(chan bool, 1)
	if !h.post(func() { accepted <- h.fastSet(p, id, level) }) {
		return false
	}
	select {
	case ok := <-accepted:
		return ok
	case <-h.done:
		// The actor ended; a job it ran has already answered.
		select {
		case ok := <-accepted:
			return ok
		default:
			return false
		}
	}
}

// definite reports a failure whose request certainly did not take effect
// unseen: the extension or Pi answered it, or it was never sent.
func definite(err error) bool {
	var ext *rpc.ExtensionError
	var rejected *rpc.ResponseError
	return errors.As(err, &ext) || errors.As(err, &rejected) || errors.Is(err, rpc.ErrExtensionUnavailable)
}

type fastResult struct {
	state                     codexfast.State
	absent, saved, saveUnsure bool
	err                       error
}

// prepareFast runs outside the actor against a captured writer (pi-goui
// Session.Prepare): probe the capability, save a level chosen without a
// writer, otherwise restore the daemon's level in memory only.
func prepareFast(ctx context.Context, m *fastMode, c *rpc.Client, snap fastSnapshot) (r fastResult) {
	if snap.save {
		defer func() { m.endSave(snap.revision, r.saved || r.saveUnsure) }()
	}
	// Each call has its own limit: a save that never answers must not leave
	// the restore below without time.
	call := func(op func(context.Context, codexfast.Caller, string) (codexfast.State, error)) (codexfast.State, error) {
		ctx, cancel := context.WithTimeout(ctx, fastTimeout)
		defer cancel()
		return op(ctx, c, snap.level)
	}
	_, err := call(func(ctx context.Context, c codexfast.Caller, _ string) (codexfast.State, error) {
		return codexfast.Get(ctx, c)
	})
	if errors.Is(err, rpc.ErrExtensionUnavailable) {
		return fastResult{absent: true}
	}
	if err != nil {
		return fastResult{err: fmt.Errorf("read Codex mode: %w", err)}
	}
	if snap.startupErr != nil {
		return fastResult{err: fmt.Errorf("read Codex startup default: %w", snap.startupErr)}
	}
	// A failed save must not block the writer: run at the chosen level and
	// leave the save to the next writer, unless its outcome is unknown.
	if snap.save {
		st, err := call(codexfast.Set)
		r.saved = err == nil && st.Level == snap.level
		r.saveUnsure = err != nil && !definite(err)
		if r.saved {
			r.state = st
			return r
		}
	}
	st, err := call(codexfast.Apply)
	if err != nil {
		r.err = fmt.Errorf("restore instance Codex mode %q (update codex-fast and pi-ui): %w", snap.level, err)
		return r
	}
	r.state = st
	return r
}

// handleFast is the actor's view of its writer's Codex mode.
type handleFast struct {
	client      *rpc.Client // writer the fields below describe
	applied     uint64      // daemon revision this writer runs at
	unavailable bool        // the writer lacks the capability
	state       codexfast.State
	preparing   bool
	waiters     []fastWaiter
}

type fastWaiter struct {
	prompt bool // only prompts must not run at a stale level
	then   func(error)
}

// fastEffective is the level this writer actually runs at; empty if unknown
// or unsupported.
func (h *handle) fastEffective() string {
	f := &h.fast
	if h.client == nil || f.client != h.client || f.unavailable || !f.state.Available() {
		return ""
	}
	return f.state.Level
}

func (h *handle) fastNeeded() bool {
	f := &h.fast
	if h.client == nil {
		return false
	}
	return f.client != h.client || !f.unavailable && f.applied != h.s.fast.current()
}

// fastReady runs then once a prompt may be sent: the writer runs at the
// daemon's level or lacks the capability. Other commands wait only behind
// queued prompts, keeping the order of one connection's requests.
func (h *handle) fastReady(prompt bool, then func(error)) {
	f := &h.fast
	if h.client == nil || h.phase != proto.PhaseLive || len(f.waiters) == 0 && (!prompt || !h.fastNeeded()) {
		then(nil)
		return
	}
	f.waiters = append(f.waiters, fastWaiter{prompt, then})
	if !f.preparing {
		h.fastPrepare()
	}
}

// fastRelease answers the queued commands. A fatal error (writer gone)
// fails every one; a preparation failure fails only prompts.
func (h *handle) fastRelease(err error, fatal bool) {
	waiters := h.fast.waiters
	h.fast.waiters = nil
	for _, w := range waiters {
		if fatal || w.prompt {
			w.then(err)
		} else {
			w.then(nil)
		}
	}
}

func (h *handle) fastPrepare() {
	f := &h.fast
	c, snap := h.client, h.s.fast.capture()
	f.preparing = true
	h.ops.Go(func() {
		r := prepareFast(h.s.ctx, h.s.fast, c, snap)
		h.post(func() {
			if c != h.client {
				return // resetLive released the waiters
			}
			f.preparing = false
			if err := h.fastCommit(c, snap, r); err != nil {
				if !slices.ContainsFunc(f.waiters, func(w fastWaiter) bool { return w.prompt }) {
					h.notify(err)
				}
				h.fastRelease(problem(proto.CodeBackend, "cannot prepare the Codex mode; prompt not sent: "+err.Error()), false)
				return
			}
			if h.phase == proto.PhaseLive && h.fastNeeded() {
				h.fastPrepare() // the daemon's level moved meanwhile
				return
			}
			h.fastRelease(nil, false)
		})
	})
}

// fastCommit applies a preparation of the current writer on the actor.
func (h *handle) fastCommit(c *rpc.Client, snap fastSnapshot, r fastResult) error {
	m := h.s.fast
	if r.saveUnsure {
		// prepareFast already cleared unsaved: never resend this write.
		h.notify(errors.New("Codex mode save outcome unknown; not retried"))
	}
	if r.err != nil {
		return r.err
	}
	f := &h.fast
	f.client, f.applied, f.unavailable, f.state = c, snap.revision, r.absent, r.state
	m.register(h, !r.absent)
	h.publish()
	return nil
}

// fastSync adopts a new daemon revision on a writer that is already prepared.
func (h *handle) fastSync() {
	f := &h.fast
	if h.client != nil && h.phase == proto.PhaseLive && f.client == h.client && !f.unavailable && !f.preparing && h.fastNeeded() {
		h.fastPrepare()
	}
}

// fastReset forgets the stopped writer and fails commands waiting for it.
func (h *handle) fastReset(err error) {
	h.fastRelease(err, true)
	h.fast = handleFast{}
	h.s.fast.register(h, false)
}

// fastSet saves level through this writer if it has the capability; it
// reports whether it took the request. If so it releases the save slot and
// replies once the extension answered.
func (h *handle) fastSet(p *peer, id uint64, level string) bool {
	f := &h.fast
	if h.client == nil || h.phase != proto.PhaseLive || f.client != h.client || f.unavailable || !f.state.Available() {
		return false
	}
	m := h.s.fast
	c, rev := h.client, m.current()
	// Certify the writer afterwards only if it already ran at rev with no
	// restore in flight that could land after the save.
	settled := !f.preparing && f.applied == rev
	h.inflight++
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(h.s.ctx, fastTimeout)
		defer cancel()
		st, err := codexfast.Set(ctx, c, level)
		// Record the outcome even if this writer has stopped meanwhile, so the
		// daemon's level matches what the extension saved.
		res, rerr, applied := m.saveDone(rev, level, st, err)
		if !h.post(func() {
			h.inflight--
			h.fastSetDone(c, st, err, rev, settled, applied)
			p.reply(id, res, rerr)
		}) {
			p.reply(id, res, rerr)
		}
	})
	return true
}

// saveDone ends an explicit save: it releases the slot and adopts the saved
// level unless another change overtook the save. applied is the revision the
// saving writer now runs at (0 if none). The reply is the requested level or
// an error, never another level.
func (m *fastMode) saveDone(rev uint64, level string, st codexfast.State, err error) (res any, rerr error, applied uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saving = false
	switch {
	case errors.Is(err, rpc.ErrExtensionUnavailable):
		return nil, problem(proto.CodeBackend, "Cannot save Codex mode: capability unavailable"), 0
	case err != nil && definite(err):
		return nil, problem(proto.CodeBackend, "Save Codex mode failed: "+err.Error()), 0
	case err != nil:
		return nil, problem(proto.CodeUnknown, "Codex mode save outcome unknown; not retried: "+err.Error()), 0
	}
	if m.revision != rev {
		if st.Level == level && m.level == level {
			// This save's own codex.settings-saved fact arrived first.
			return m.stateLocked(), nil, m.revision
		}
		// Another save (e.g. /codex-fast inside a Pi) overtook this one; its
		// level stays and the writers converge on it.
		return nil, problem(proto.CodeBusy, "Codex mode changed meanwhile; try again"), 0
	}
	m.savedLocked(st.Level)
	if st.Level != level {
		return nil, problem(proto.CodeBackend, fmt.Sprintf("Codex mode save returned %q; expected %q", st.Level, level)), m.revision
	}
	return m.stateLocked(), nil, m.revision
}

// fastSetDone updates this writer after its save on the actor.
func (h *handle) fastSetDone(c *rpc.Client, st codexfast.State, err error, rev uint64, settled bool, applied uint64) {
	f := &h.fast
	if c != h.client || f.client != c {
		return
	}
	switch {
	case errors.Is(err, rpc.ErrExtensionUnavailable):
		f.state, f.unavailable = codexfast.State{}, true
		h.s.fast.register(h, false)
	case err != nil:
		return
	default:
		f.state = st
		if applied != 0 && settled && !f.preparing && f.applied == rev {
			f.applied = applied // this writer already runs at the saved level
		}
	}
	h.publish()
}

// fastSaved handles the extension's codex.settings-saved fact, e.g. after
// /codex-fast inside Pi. It does not certify this writer: an older apply may
// still be in flight.
func (h *handle) fastSaved(data json.RawMessage) {
	var v struct {
		Level string `json:"level"`
	}
	f := &h.fast
	if json.Unmarshal(data, &v) != nil || h.client == nil || f.client != h.client || f.unavailable || !slices.Contains(f.state.Levels, v.Level) {
		return
	}
	f.state.Level = v.Level
	m := h.s.fast
	m.mu.Lock()
	m.savedLocked(v.Level)
	m.mu.Unlock()
}
