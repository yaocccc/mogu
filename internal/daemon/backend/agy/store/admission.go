package store

import (
	"sync"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Drivers sharing a canonical root share writer slots and unknown-outcome
// fences. Readers and writers of other conversations never take this slot.
var writers sync.Map // driver.NativeKey -> ErrBusy or ErrUnavailable

func (s *Store) AcquireWriter(id string) error {
	if reason, held := writers.LoadOrStore(s.scope.keyUnchecked(id), driver.ErrBusy); held {
		return reason.(error)
	}
	return nil
}

func (s *Store) FinishWriter(id string, fence bool) {
	key := s.scope.keyUnchecked(id)
	if fence {
		writers.Store(key, driver.ErrUnavailable)
	} else {
		writers.CompareAndDelete(key, driver.ErrBusy)
	}
}
