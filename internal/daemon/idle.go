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
		h.routes.idle.start(cfg.IdleTimeout, false)
		return
	}
	q := &h.s.idle
	q.mu.Lock()
	defer q.mu.Unlock()
	h.routes.idle.start(cfg.IdleTimeout, true)
	q.count++
	q.waiting = append(q.waiting, h.routes.idle.wake)
	h.s.wakeOldestLocked()
}

func (h *handle) idleAlarm() time.Time {
	if h.routes.idle.wake != nil {
		q := &h.s.idle
		q.mu.Lock()
		defer q.mu.Unlock()
		if h.s.oldestIdleLocked() == h.routes.idle.wake {
			return h.routes.idle.deadline.Add(h.s.cfg.MinIdleDuration - h.s.cfg.IdleTimeout)
		}
	}
	return h.routes.idle.deadline
}

func (h *handle) dequeueIdleLocked() {
	q := &h.s.idle
	if i := slices.Index(q.waiting, h.routes.idle.wake); i >= 0 {
		q.waiting = slices.Delete(q.waiting, i, i+1)
		h.s.wakeOldestLocked()
	}
}

func (h *handle) deferIdleCheck(early bool) {
	if h.routes.idle.wake != nil {
		q := &h.s.idle
		q.mu.Lock()
		h.dequeueIdleLocked()
		q.mu.Unlock()
	}
	h.routes.idle.deferCheck(early, h.s.cfg.IdleTimeout)
}

func (h *handle) endIdle() {
	h.leaveIdle(false)
}

// Recheck pressure and consume the slot atomically before committing an
// early release. Activity and ordinary timeout leave unconditionally.
func (h *handle) leaveIdle(early bool) bool {
	if h.routes.idle.wake != nil {
		q := &h.s.idle
		q.mu.Lock()
		defer q.mu.Unlock()
		if early && h.s.oldestIdleLocked() != h.routes.idle.wake {
			return false
		}
		q.count--
		h.dequeueIdleLocked()
	}
	h.routes.idle.end()
	return true
}

// Only the wake channel is shared with the server's pressure queue. Ending
// a period does not cancel the outstanding native query or allow a second
// one to start. Its result must still belong to this exact period.
type bindingIdle struct {
	deadline   time.Time
	wake       chan struct{}
	generation uint64
	checking   bool
}

func (i *bindingIdle) start(timeout time.Duration, pressure bool) {
	i.generation++
	i.deadline = time.Now().Add(timeout)
	if pressure {
		i.wake = make(chan struct{}, 1)
	}
}

func (i *bindingIdle) end() {
	if !i.deadline.IsZero() {
		i.generation++
		i.deadline = time.Time{}
		i.wake = nil
	}
}

func (i *bindingIdle) beginCheck() (generation uint64, early bool) {
	i.checking = true
	return i.generation, time.Now().Before(i.deadline)
}

func (i *bindingIdle) finishCheck(generation uint64) bool {
	i.checking = false
	return i.generation == generation
}

// An inconclusive pressure check only yields the head of the queue. Never
// postpone the ordinary timeout, even if the query crossed that deadline.
func (i *bindingIdle) deferCheck(early bool, timeout time.Duration) {
	if !early {
		i.deadline = time.Now().Add(timeout)
	}
}
