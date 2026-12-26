package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/require"
)

func TestBindingCloseOwnership(t *testing.T) {
	t.Parallel()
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
