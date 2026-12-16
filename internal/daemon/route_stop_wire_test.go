//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestControllerPiAbortMissingAck(t *testing.T) {
	t.Setenv("MOGU_TEST_ABORT_BARRIER", "1")
	e, m := controllerPi(t)
	h := m.Session
	e.submit(h, e.pi, "run", "/controller-hold", m.SelectionVersion, "accepted")
	e.submit(h, e.pi, "later", "after", m.SelectionVersion, "queued")
	require.NoError(t, os.WriteFile(filepath.Join(e.root, "allow-abort-idle"), nil, 0600))
	epoch := e.w.snapshot(h).Meta.BindingEpoch
	abort := e.w.send(proto.MethodSessionAbort, proto.SessionRef{Session: h, Operation: "run", BindingEpoch: &epoch})
	e.await(t, "run", "failed") // Pi settled and proved idle, but never replies to abort.
	require.That(t, e.w.wait(abort, nil) != nil, "missing abort ACK reported as success")
	meta := e.w.snapshot(h).Meta
	require.That(t, meta.QueuePaused && !meta.Busy && e.op("later").State == "queued", meta)
	e.w.call(proto.MethodSessionResumePending, proto.SessionRef{Session: h}, nil)
	e.await(t, "later", "completed")
	_, calls := e.piCalls(t)
	require.That(t, slices.Equal(calls, []string{"/controller-hold", "after"}), calls)
}
