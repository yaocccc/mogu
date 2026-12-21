package daemon

import "time"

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
