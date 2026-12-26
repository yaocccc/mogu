package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Declare only the semantics under test, retaining the fake's optional methods.
type executionFake struct {
	*drivertest.Fake
	policy driver.ExecutionPolicy
}

func (d *executionFake) ExecutionPolicy() driver.ExecutionPolicy { return d.policy }

func TestExecutionPolicyEOF(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, kind                string
		eof                       driver.EOFPolicy
		closing, released, fenced bool
	}{
		{name: "plain pi", kind: "pi"},
		{name: "plain codex", kind: "codex"},
		{name: "release", kind: "fake", eof: driver.ReleaseOnEOF, released: true},
		{name: "already closing", kind: "fake", eof: driver.ReleaseOnEOF, closing: true},
		{name: "fenced during probe", kind: "fake", eof: driver.FencedReleaseOnEOF, closing: true, released: true, fenced: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := drivertest.New(drivertest.Config{Kind: tc.kind})
			var d driver.Driver = f
			if tc.eof != driver.RetainOnEOF {
				d = &executionFake{Fake: f, policy: driver.ExecutionPolicy{EOF: tc.eof}}
			}
			reg, err := driver.NewRegistry(driver.Instance{ID: "worker", Kind: tc.kind, Driver: d, Health: driver.Ready})
			require.NoError(t, err)
			h := newHandle(&Server{ctx: t.Context(), backends: reg}, "", t.TempDir())
			r := &h.routes
			w, err := r.controller.Open(t.Context(), reg, "worker", driver.OpenRequest{Epoch: 1, CWD: h.state.Cwd})
			require.NoError(t, err)
			t.Cleanup(func() {
				close(h.done)
				_ = w.Close()
				h.ops.Wait()
			})
			r.writer, r.epoch, h.phase = w, 1, proto.PhaseLive
			h.watchRoute(w)
			reviewGuardPost(t, h) // IdentityReady
			if tc.closing {
				_, ok := r.beginCloseProbe()
				require.That(t, ok, "close probe not admitted")
			}
			require.NoError(t, w.Close())
			reviewGuardPost(t, h) // EOF
			require.That(t, r.paused && r.releasing(w) == tc.released && r.cleanupFenced == tc.fenced, h.phase, r.cleanupFenced)
			if tc.released {
				reviewGuardPost(t, h)
			}
			require.That(t, (r.writer == nil) == tc.released && r.cleanupFenced == tc.fenced, h.phase, r.cleanupFenced)
			if !tc.released || tc.fenced {
				require.That(t, h.phase == proto.PhaseFailed && h.failure == "writer exited", h.phase, h.failure)
			} else {
				require.That(t, h.phase == proto.PhaseCold, h.phase)
			}
		})
	}
}
