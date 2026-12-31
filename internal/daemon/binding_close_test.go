package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/require"
)

func TestIdentityReleaseSeparatesRuntimeFromStorage(t *testing.T) {
	w := new(execution.Session)
	b := sessionBinding{writer: w}
	c, ok := b.beginIdentityRelease(w)
	require.That(t, ok && b.finishIdentityRelease(c, driver.ErrUnconfirmedExit, false))
	require.That(t, b.writer == nil && b.writeFenced() && !b.closing(), "kept reaped writer or trusted its storage")
}

func TestBindingCloseOwnership(t *testing.T) {
	w, other := new(execution.Session), new(execution.Session)
	r := &sessionBinding{writer: w, epoch: 7}
	first, ok := r.beginCloseProbe()
	require.That(t, ok && r.finishClose(first), "busy probe did not return to idle")
	probe, ok := r.beginCloseProbe()
	require.That(t, ok && !r.finishClose(first) && r.ownsProbe(probe), "old probe cleared retry")

	release, ok := r.beginRelease()
	require.That(t, ok && !r.finishClose(probe) && r.releasing(w) && !r.releasing(other), "lost release owner")
	_, probed := r.beginCloseProbe()
	_, released := r.beginRelease()
	require.That(t, !probed && !released && r.finishClose(release), "active release displaced")

	// Failed cleanup leaves the writer available for a close retry only.
	r.cleanupFenced = true
	require.That(t, !r.closing() && r.writeFenced(), "cleanup confused with active close")
	retry, ok := r.beginRelease()
	require.That(t, ok && !r.finishClose(release), "old release cleared retry")
	r.writer = other
	require.That(t, !r.finishClose(retry), "release accepted for replacement writer")
	r.writer = w
	r.epoch++
	require.That(t, !r.finishClose(retry), "release accepted for replacement epoch")
}

func TestCleanupOnlyBindingReleaseRules(t *testing.T) {
	for _, tc := range []struct {
		name       string
		saved      bool
		err        error
		wantDetach bool
		wantFenced bool
	}{
		{name: "retry_still_failing", saved: true, err: driver.ErrBusy, wantDetach: false, wantFenced: true},
		{name: "saved_clean_release", saved: true, err: nil, wantDetach: true, wantFenced: false},
		{name: "saved_unconfirmed_exit", saved: true, err: driver.ErrUnconfirmedExit, wantDetach: true, wantFenced: false},
		{name: "draft_clean_release_stays_fenced", saved: false, err: nil, wantDetach: true, wantFenced: true},
		{name: "draft_unconfirmed_exit_stays_fenced", saved: false, err: driver.ErrUnconfirmedExit, wantDetach: true, wantFenced: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b sessionBinding
			epoch, ok := b.reserveResume("worker")
			require.That(t, ok && epoch == 1)
			w := new(execution.Session)
			b.attachCleanup(w)
			require.That(t, b.writer == w && b.writerInstance == "worker" && b.cleanupOnly && b.cleanupFenced && b.writeFenced())
			c, ok := b.beginRelease()
			require.That(t, ok && b.finishClose(c))
			require.That(t, !b.applyRelease(tc.err, releaseForce, tc.saved))
			require.That(t, (b.writer == nil) == tc.wantDetach && b.cleanupFenced == tc.wantFenced && b.cleanupOnly == !tc.wantDetach,
				b.writer == nil, b.cleanupFenced, b.cleanupOnly)
		})
	}
}
