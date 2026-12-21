package daemon

import "github.com/yaocccc/mogu/internal/daemon/execution"

type bindingClosePhase uint8

const (
	closeIdle    bindingClosePhase = iota
	closeProbing                   // fences writes through a live rename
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

func (r *routeState) closing() bool { return r.close.phase != closeIdle }

// Cleanup can outlive a release. It blocks writes, not another close.
func (r *routeState) writeFenced() bool { return r.closing() || r.cleanupFenced }

// Events still count as activity during a probe. Only release silences them.
func (r *routeState) releasing(w *execution.Session) bool {
	return r.close.phase == closeReleasing && r.close.writer == w
}

func (r *routeState) ownsClose(c bindingClose) bool {
	return c.phase != closeIdle && r.close == c && r.writer == c.writer && r.epoch == c.epoch
}

func (r *routeState) ownsProbe(c bindingClose) bool {
	return c.phase == closeProbing && r.ownsClose(c)
}

func (r *routeState) beginCloseProbe() (bindingClose, bool) {
	if r.writer == nil || r.closing() {
		return bindingClose{}, false
	}
	r.close = bindingClose{closeProbing, r.writer, r.epoch, r.close.generation + 1}
	return r.close, true
}

// Direct release, successful probe, or a terminal failure superseding a
// probe. A release can never supersede another release.
func (r *routeState) beginRelease() (bindingClose, bool) {
	if r.writer == nil || r.closing() && !r.ownsProbe(r.close) {
		return bindingClose{}, false
	}
	r.close = bindingClose{closeReleasing, r.writer, r.epoch, r.close.generation + 1}
	return r.close, true
}

func (r *routeState) finishClose(c bindingClose) bool {
	if !r.ownsClose(c) {
		return false
	}
	r.close = bindingClose{generation: c.generation}
	return true
}
