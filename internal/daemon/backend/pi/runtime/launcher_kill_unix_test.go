//go:build unix

package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestForcedCloseKillsDirectLauncherOutsideOriginalProcessGroup(t *testing.T) {
	shortExitGrace(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "switch-pgrp")
	const script = `#!/usr/bin/env python3
import os, sys, time
r1, w1 = os.pipe()
r2, w2 = os.pipe()
child = os.fork()
if child == 0:
    os.close(r1)
    os.close(w2)
    os.setpgid(0, 0)
    os.write(w1, b"1")
    os.close(w1)
    os.read(r2, 1)
    os._exit(0)
os.close(w1)
os.close(r2)
os.read(r1, 1)
os.close(r1)
os.setpgid(0, child)
os.write(w2, b"1")
os.close(w2)
os.waitpid(child, 0)
assert os.getpgrp() != os.getpid()
sys.stdout.write('{"type":"ready"}\n')
sys.stdout.flush()
# Ignore stdin EOF to force forced-shutdown kill(); bound lifetime as a safety net.
time.sleep(30)
`
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o700))

	t.Setenv("HOME", dir)
	c, err := startDirect(Config{Bin: bin, AgentDir: dir, NoSession: true})
	require.NoError(t, err)
	pid := c.PID()
	require.That(t, pid > 0, "expected positive launcher PID")
	t.Cleanup(func() {
		// Guarantee zero leaked process if the test fails before reaping.
		if c.cmd != nil && c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		_ = c.Close()
	})

	select {
	case ev, ok := <-c.Events():
		require.Thatf(t, ok && strings.Contains(string(ev.Data), `"ready"`), "unexpected startup event: ok=%v ev=%+v", ok, ev)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for launcher ready event")
	}

	// Close must force-kill the launcher even though its original process group
	// is already empty (ESRCH from KillGroup).
	_ = c.Close()

	select {
	case <-c.done:
	default:
		t.Fatalf("launcher pid %d was not reaped after forced Close", pid)
	}
	err = syscall.Kill(pid, 0)
	require.Thatf(t, err == syscall.ESRCH, "launcher pid %d still alive after forced Close: err=%v", pid, err)
}
