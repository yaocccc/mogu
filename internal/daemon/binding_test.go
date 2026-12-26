package daemon

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/require"
)

func TestBindingAcquisitionAndCleanup(t *testing.T) {
	t.Parallel()
	var b sessionBinding
	require.That(t, b.reserveCreation("creator") == 1 && b.writerInstance == "creator", "creation lost cleanup owner")
	w := new(execution.Session) // no policy opting into failed cleanup fencing
	b.attachWriter(w)
	if _, ok := b.reserveResume("other"); ok {
		t.Fatal("replaced attached writer")
	}
	release := func(force bool, err error) {
		t.Helper()
		c, ok := b.beginRelease()
		require.That(t, ok && b.finishClose(c), "release rejected")
		require.That(t, !b.applyRelease(err, force, false, false), "ordinary cleanup treated as EOF")
	}
	release(false, driver.ErrBusy)
	require.That(t, b.writer == w && !b.writeFenced(), "ordinary failure lost writer or forced a fence")
	release(true, driver.ErrBusy)
	require.That(t, b.writer == w && b.writeFenced() && !b.closing(), "forced failure lost cleanup fence")
	release(true, nil)
	require.That(t, b.writer == nil && !b.writeFenced(), "successful retry did not release writer")

	epoch, ok := b.reserveResume("next")
	require.That(t, ok && epoch == 2, "resume reset epoch")
	_, ok = b.reserveResume("other")
	require.That(t, !ok, "second acquisition displaced pending open")
	b.attachWriter(nil)
	require.That(t, b.writer == nil && b.writerInstance == "creator", "failed resume published instance")
	epoch, ok = b.reserveResume("next")
	require.That(t, ok && epoch == 3, "failed acquisition did not consume epoch")
	partial := new(execution.Session)
	b.attachWriter(partial)
	b.fenceCleanup(w, 1)
	require.That(t, b.writer == partial && b.writerInstance == "next" && !b.writeFenced(), "partial writer lost or fenced by old result")
}

func TestBindingEventOwnership(t *testing.T) {
	t.Parallel()
	h, _ := reviewGuardHandle(t)
	b := &h.routes.sessionBinding
	w := b.writer
	src := w.Source()
	other := src
	other.Key.Namespace += "-other"
	_, ok := b.beginCloseProbe()
	require.That(t, ok && b.acceptsEvent(w, src) && !b.acceptsEvent(w, other), "probe dropped activity or accepted another key")
	require.That(t, !b.acceptsEvent(new(execution.Session), src), "accepted event from a different writer")
	_, ok = b.beginRelease()
	require.That(t, ok && !b.acceptsEvent(w, src), "release accepted late event")
}

func TestBindingLateIdleProof(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"close attempt", "new period"} {
		t.Run(change, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h, d := reviewGuardHandle(t)
				h.s.cfg.IdleTimeout = time.Minute
				deadline := h.nextAlarm()
				h.confirmNeutralIdle()
				<-d.entered
				if change == "close attempt" {
					c, ok := h.routes.beginCloseProbe()
					require.That(t, ok && h.routes.finishClose(c), "probe failed")
				} else {
					h.inflight++
					require.That(t, h.nextAlarm().IsZero(), "work did not interrupt idle")
					h.inflight--
					h.nextAlarm() // same clock tick and writer, different idle period
				}
				close(d.release)
				reviewGuardPost(t, h)
				require.That(t, !h.routes.closing() && h.nextAlarm().Equal(deadline), "old proof released writer or postponed idle")
				h.ops.Wait()
			})
		})
	}
}
