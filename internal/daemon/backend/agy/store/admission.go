package store

import (
	"slices"
	"sync"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Configured roots are unique, but injected drivers can share a canonical
// store. Keep admission and unknown-outcome fences for the daemon lifetime.
// No lock spans I/O or a callback: in particular an actor recording a delete
// may itself try to read the store.
var admissions sync.Map // namespace -> *admission

type admission struct {
	mu        sync.Mutex
	users     int
	deleting  bool
	processes []<-chan struct{}
	writers   map[string]bool
	fenced    map[string]bool
}

func (sc Scope) admission() *admission {
	a, _ := admissions.LoadOrStore(sc.Namespace(), &admission{
		writers: make(map[string]bool),
		fenced:  make(map[string]bool),
	})
	return a.(*admission)
}

func (s *Store) TryUse() bool {
	a := s.gate
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.deleting {
		return false
	}
	a.users++
	return true
}

func (s *Store) EndUse() {
	a := s.gate
	a.mu.Lock()
	a.users--
	a.mu.Unlock()
}

func (s *Store) AcquireWriter(id string) error {
	a := s.gate
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fenced[id] {
		return driver.ErrUnavailable
	}
	if a.writers[id] || a.deleting {
		return driver.ErrBusy
	}
	a.writers[id] = true
	return nil
}

func (s *Store) FinishWriter(id string, fence bool) {
	a := s.gate
	a.mu.Lock()
	delete(a.writers, id)
	if fence {
		a.fenced[id] = true
	}
	a.mu.Unlock()
}

// Process lifetime is independent of the writer slot: even a failed new
// session with no ID can outlive Close's bounded cleanup wait.
func (s *Store) TrackProcess(reaped <-chan struct{}) {
	a := s.gate
	a.mu.Lock()
	a.pruneReaped()
	a.processes = append(a.processes, reaped)
	a.mu.Unlock()
}

func (a *admission) pruneReaped() {
	a.processes = slices.DeleteFunc(a.processes, func(done <-chan struct{}) bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
}

type Deletion struct{ store *Store }

func (s *Store) BeginDeletion(id string) (*Deletion, error) {
	a := s.gate
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fenced[id] {
		return nil, driver.ErrUnavailable
	}
	a.pruneReaped()
	if a.deleting || a.users != 0 || len(a.writers) != 0 || len(a.processes) != 0 {
		return nil, driver.ErrBusy
	}
	a.deleting = true
	return &Deletion{store: s}, nil
}

func (d *Deletion) End() {
	a := d.store.gate
	d.store = nil
	a.mu.Lock()
	a.deleting = false
	a.mu.Unlock()
}
