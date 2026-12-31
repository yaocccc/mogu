package daemon

import (
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
)

type bindingClosePhase uint8

const (
	closeIdle    bindingClosePhase = iota
	closeProbing                   // fences writes during the idle probe
	closeReleasing
)

// Actor-owned. Each async result carries a copy, not just the writer: a
// failed attempt can leave the same writer and epoch available for retry.
type bindingClose struct {
	phase      bindingClosePhase
	writer     *execution.Session
	epoch      uint64
	generation uint64
}

func (b *sessionBinding) closing() bool { return b.close.phase != closeIdle }

// Cleanup can outlive a release. It blocks writes, not another close.
func (b *sessionBinding) writeFenced() bool { return b.closing() || b.cleanupFenced }

// Events still count as activity during a probe. Only release silences them.
func (b *sessionBinding) releasing(w *execution.Session) bool {
	return b.close.phase == closeReleasing && b.close.writer == w
}

func (b *sessionBinding) ownsClose(c bindingClose) bool {
	return c.phase != closeIdle && b.close == c && b.matchesWriter(c.writer, c.epoch)
}

func (b *sessionBinding) ownsProbe(c bindingClose) bool {
	return c.phase == closeProbing && b.ownsClose(c)
}

func (b *sessionBinding) beginCloseProbe() (bindingClose, bool) {
	if b.writer == nil || b.closing() {
		return bindingClose{}, false
	}
	b.close = bindingClose{closeProbing, b.writer, b.epoch, b.close.generation + 1}
	return b.close, true
}

// Direct release, successful probe, or a terminal failure superseding a
// probe. A release can never supersede another release.
func (b *sessionBinding) beginRelease() (bindingClose, bool) {
	if b.writer == nil || b.closing() && !b.ownsProbe(b.close) {
		return bindingClose{}, false
	}
	b.close = bindingClose{closeReleasing, b.writer, b.epoch, b.close.generation + 1}
	return b.close, true
}

func (b *sessionBinding) finishClose(c bindingClose) bool {
	if !b.ownsClose(c) {
		return false
	}
	b.close = bindingClose{generation: c.generation}
	return true
}

// Both unexpected EOF and identity loss invalidate outstanding proofs and
// require a cleanup fence independent of the release token.
func (b *sessionBinding) writerLost() {
	b.activity++
	b.cleanupFenced = true
}

// Identity loss supersedes a probe, never a release. Fence before the
// actor interrupts operations, since that can publish intermediate state.
func (b *sessionBinding) beginIdentityRelease(w *execution.Session) (bindingClose, bool) {
	if w == nil || b.cleanupFenced || !b.matchesWriter(w, w.Source().Epoch) {
		return bindingClose{}, false
	}
	c, ok := b.beginRelease()
	if ok {
		b.writerLost()
	}
	return c, ok
}

func (b *sessionBinding) finishIdentityRelease(c bindingClose, err error, private bool) bool {
	if !b.finishClose(c) {
		return false
	}
	if driver.BindingReleased(err) {
		// Only a clean release of a bound session permits an explicit
		// reopen. Resource cleanup alone can never finalize a draft.
		b.detachWriter()
		b.cleanupFenced = private || err != nil
	}
	return true
}

// Apply only after finishClose accepts the release and the actor has
// dropped the old writer's display and dialogs. A failed Close normally
// retains the slot for retry. Forced cleanup fences writes even when the
// execution policy doesn't turn the failure into a terminal writer exit.
func (b *sessionBinding) applyRelease(err error, mode releaseMode, saved bool) (failed bool) {
	exited := mode == releaseExited
	cleanupOnly := b.cleanupOnly
	fenceFailure := b.writer.ExecutionPolicy().FenceCleanupFailure
	if driver.BindingReleased(err) {
		b.detachWriter()
	}
	if cleanupOnly {
		// A failed open never owned a live writer. Reaping releases the
		// runtime slot for a saved session, never a private draft.
		b.cleanupFenced = !driver.BindingReleased(err) || !saved
		return fenceFailure && err != nil
	}
	if mode == releaseForce || fenceFailure {
		b.cleanupFenced = exited || err != nil
	}
	if exited && err == driver.ErrUnconfirmedExit && saved {
		// Reaping releases only the runtime fence, not delivery or native mutation fences.
		b.cleanupFenced = false
	}
	return exited || fenceFailure && err != nil
}

// Failed mutation cleanup must not fence a replacement writer.
func (b *sessionBinding) fenceCleanup(w *execution.Session, epoch uint64) {
	if w != nil && b.matchesWriter(w, epoch) {
		b.cleanupFenced = true
	}
}
