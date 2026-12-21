package daemon

import (
	"slices"
	"sync"
	"time"
)

// One entry per continuous idle period, in the order writers became idle.
// Only the head can use the shorter deadline. A failed native check leaves
// the writer counted, but gives the next writer a chance until timeout.
type idleQueue struct {
	mu      sync.Mutex
	count   int
	waiting []chan struct{}
}

func (s *Server) oldestIdleLocked() chan struct{} {
	q := &s.idle
	if q.count > s.cfg.MaxIdleInstances && len(q.waiting) > 0 {
		return q.waiting[0]
	}
	return nil
}

// Wake hints only cause the actor to recalculate its alarm. Never wait for
// another actor or inspect its writer state under the queue lock.
func (s *Server) wakeOldestLocked() {
	select {
	case s.oldestIdleLocked() <- struct{}{}:
	default:
	}
}

func (h *handle) startIdle() {
	cfg := &h.s.cfg
	if cfg.MaxIdleInstances == 0 || cfg.MinIdleDuration >= cfg.IdleTimeout {
		h.idleDeadline = time.Now().Add(cfg.IdleTimeout)
		return
	}
	q := &h.s.idle
	q.mu.Lock()
	defer q.mu.Unlock()
	h.idleDeadline = time.Now().Add(cfg.IdleTimeout)
	h.idleWake = make(chan struct{}, 1)
	q.count++
	q.waiting = append(q.waiting, h.idleWake)
	h.s.wakeOldestLocked()
}

func (h *handle) idleAlarm() time.Time {
	if h.idleWake != nil {
		q := &h.s.idle
		q.mu.Lock()
		defer q.mu.Unlock()
		if h.s.oldestIdleLocked() == h.idleWake {
			return h.idleDeadline.Add(h.s.cfg.MinIdleDuration - h.s.cfg.IdleTimeout)
		}
	}
	return h.idleDeadline
}

func (h *handle) dequeueIdleLocked() {
	q := &h.s.idle
	if i := slices.Index(q.waiting, h.idleWake); i >= 0 {
		q.waiting = slices.Delete(q.waiting, i, i+1)
		h.s.wakeOldestLocked()
	}
}

// Don't retry an inconclusive pressure check in a loop or postpone the
// ordinary timeout. Only a failed timeout starts a new full interval.
func (h *handle) deferIdleCheck(early bool) {
	if h.idleWake != nil {
		q := &h.s.idle
		q.mu.Lock()
		h.dequeueIdleLocked()
		q.mu.Unlock()
	}
	if !early {
		h.idleDeadline = time.Now().Add(h.s.cfg.IdleTimeout)
	}
}

func (h *handle) endIdle() {
	h.leaveIdle(false)
}

// Recheck pressure and consume the slot atomically before committing an
// early release. Activity and ordinary timeout leave unconditionally.
func (h *handle) leaveIdle(early bool) bool {
	if h.idleWake != nil {
		q := &h.s.idle
		q.mu.Lock()
		defer q.mu.Unlock()
		if early && h.s.oldestIdleLocked() != h.idleWake {
			return false
		}
		q.count--
		h.dequeueIdleLocked()
		h.idleWake = nil
	}
	h.idleDeadline = time.Time{}
	return true
}
