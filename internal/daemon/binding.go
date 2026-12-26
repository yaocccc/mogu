package daemon

import (
	"sync/atomic"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
)

// sessionBinding belongs to one actor, across opens and close retries. The
// controller owns the native slot; this is the actor's authority to use it.
// Neither the last epoch nor the close generation resets on detach.
type sessionBinding struct {
	controller      execution.Controller
	writer          *execution.Session
	writerInstance  string
	opening         string // instance reserved until Controller.Open returns
	epoch           uint64
	activity        uint64 // invalidates idle evidence and handoff history reads
	handoffActivity uint64 // non-HistoryStable activity; handoff tolerates a single leaf proof for the exact read leaf
	stableLeaf      string // last HistoryStable ItemID observed while tracking handoff activity
	close           bindingClose
	cleanupFenced   bool
	idle            bindingIdle
	nativeMutation  atomic.Bool // also read off-actor during file/open conflict checks
}

func (b *sessionBinding) mutating() bool { return b.nativeMutation.Load() }

// Creation has no previous owner. Reserve the instance before selecting a
// route so even a partially opened, unidentified writer is cleaned up there.
func (b *sessionBinding) reserveCreation(instance string) uint64 {
	b.writerInstance, b.opening = instance, instance
	b.epoch++
	return b.epoch
}

// The caller holds the send or control slot through attach. Even a failed
// resume consumes its epoch, but doesn't change the instance without a writer.
func (b *sessionBinding) reserveResume(instance string) (uint64, bool) {
	if b.opening != "" || b.writer != nil || b.writeFenced() {
		return 0, false
	}
	b.opening = instance
	b.epoch++
	return b.epoch, true
}

// Controller.Open verifies the source on success. A failed resume can also
// return a writer: keep it for cleanup, without watching it or going live.
// Failed creations instead close their unpublished writer directly.
func (b *sessionBinding) attachWriter(w *execution.Session) {
	if w != nil {
		b.writer, b.writerInstance = w, b.opening
	}
	b.opening = ""
}

// Detach only the runtime. Its last instance, epoch, and any independent
// cleanup fence still matter to the cold handle.
func (b *sessionBinding) detachWriter() { b.writer = nil }

func (b *sessionBinding) matchesWriter(w *execution.Session, epoch uint64) bool {
	return b.writer == w && b.epoch == epoch
}

// Events count during a probe, but never once release takes ownership.
// Check both the controller session and the full native event source.
func (b *sessionBinding) acceptsEvent(w *execution.Session, src driver.Source) bool {
	return w != nil && b.matchesWriter(w, src.Epoch) && !b.releasing(w) && src == w.Source()
}

// Identity and name changes are handled separately. Panel/stats-only updates
// and late proof of the displayed leaf still project, but don't break
// foreground idle.
func (b *sessionBinding) recordActivity(ev driver.Event, tail string) bool {
	if ev.Kind == driver.StateUpdated && ev.Live == nil && ev.State != nil {
		if ev.State.Panel != nil && *ev.State == (driver.StateUpdate{Panel: ev.State.Panel}) {
			return false
		}
		if ev.State.Stats != nil && *ev.State == (driver.StateUpdate{Stats: ev.State.Stats}) {
			return false
		}
	}
	if ev.Kind == driver.HistoryStable && ev.ItemID != "" && ev.ItemID == tail {
		return false
	}
	b.activity++
	if ev.Kind == driver.HistoryStable && ev.ItemID != "" {
		b.stableLeaf = ev.ItemID
	} else {
		b.handoffActivity++
	}
	return true
}

// handoffActivityValid allows a live handoff read to succeed if either no
// writer activity occurred during the read, or the only event was a single
// HistoryStable confirming the exact leaf that the handoff read verified.
func (b *sessionBinding) handoffActivityValid(activity, handoffActivity uint64, through string) bool {
	if b.activity == activity {
		return true
	}
	return b.handoffActivity == handoffActivity &&
		b.activity == activity+1 &&
		through != "" && b.stableLeaf == through
}

// A background probe doesn't reserve a close. Even a close that started
// and finished on the same writer while the query ran retires this proof.
type idleProof struct {
	writer   *execution.Session
	epoch    uint64
	activity uint64
	close    bindingClose
}

func (b *sessionBinding) idleProof() idleProof {
	return idleProof{b.writer, b.epoch, b.activity, b.close}
}
