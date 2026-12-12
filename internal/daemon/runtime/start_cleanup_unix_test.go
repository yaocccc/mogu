//go:build unix

package runtime

import (
	"os"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

// Inject registry contention after exec and lock inheritance, not before. A
// failed PID publication must not discard the one object that can finish the
// lease or run the pre-spawn cleanup on a previously spawned writer.
func TestStartRetainsClientAfterLeasePublicationFailure(t *testing.T) {
	agent, path := sessionFixture(t)
	t.Setenv("MOGU_LEASE_BACKEND", "plain")
	exe, err := os.Executable()
	require.NoError(t, err)
	var guard *os.File
	c, err := startSession(Config{Bin: exe, AgentDir: agent, SessionFile: path, Args: []string{"-test.run=^TestLeaseBackendProcess$", "--"}}, func(l *SessionLease, pid int) error {
		var e error
		guard, e = registryGuard(l.root)
		if e != nil {
			return e
		}
		return l.started(pid)
	})
	require.That(t, guard != nil, "post-exec fault point not reached", err)
	require.NoError(t, guard.Close())
	require.That(t, err != nil && c != nil && c.CleanupPending(), "lost cleanup-only client", err)
	t.Cleanup(func() { _ = c.Close() })
	if v := expectSessionBusy(t, agent, path); v.OwnerPID != os.Getpid() || v.Uncertain {
		t.Fatalf("lost reserved writer: %+v", v)
	}
	if e := c.Close(); e != nil || c.CleanupPending() {
		t.Fatal("cleanup did not settle", e)
	}
	next, e := AcquireSession(agent, path)
	require.NoError(t, e)
	if e = next.Close(); e != nil {
		t.Fatal(e)
	}
}
