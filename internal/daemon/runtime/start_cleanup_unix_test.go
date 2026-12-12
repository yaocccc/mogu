//go:build unix

package runtime

import (
	"os"
	"testing"
)

// Inject registry contention after exec and lock inheritance, not before. A
// failed PID publication must not discard the one object that can finish the
// lease or run the pre-spawn cleanup on a previously spawned writer.
func TestStartRetainsClientAfterLeasePublicationFailure(t *testing.T) {
	agent, path := sessionFixture(t)
	t.Setenv("MOGU_LEASE_BACKEND", "plain")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var guard *os.File
	c, err := startSession(Config{Bin: exe, AgentDir: agent, SessionFile: path, Args: []string{"-test.run=^TestLeaseBackendProcess$", "--"}}, func(l *SessionLease, pid int) error {
		var e error
		guard, e = registryGuard(l.root)
		if e != nil {
			return e
		}
		return l.started(pid)
	})
	if guard == nil {
		t.Fatal("post-exec fault point not reached", err)
	}
	if e := guard.Close(); e != nil {
		t.Fatal(e)
	}
	if err == nil || c == nil || !c.CleanupPending() {
		t.Fatal("lost cleanup-only client", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if v := expectSessionBusy(t, agent, path); v.OwnerPID != os.Getpid() || v.Uncertain {
		t.Fatalf("lost reserved writer: %+v", v)
	}
	if e := c.Close(); e != nil || c.CleanupPending() {
		t.Fatal("cleanup did not settle", e)
	}
	next, e := AcquireSession(agent, path)
	if e != nil {
		t.Fatal(e)
	}
	if e = next.Close(); e != nil {
		t.Fatal(e)
	}
}
