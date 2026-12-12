//go:build linux

package runtime

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestSessionOwnerProcess(t *testing.T) {
	if os.Getenv("MOGU_SESSION_OWNER_HELPER") == "" {
		return
	}
	exe, _ := os.Executable()
	c, err := Start(Config{Bin: exe, AgentDir: os.Getenv("MOGU_SESSION_AGENT"), SessionFile: os.Getenv("MOGU_SESSION_PATH"), Args: []string{"-test.run=^TestLeaseBackendProcess$", "--"}})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	event := <-c.Events()
	var ready struct{ PID int }
	if json.Unmarshal(event.Data, &ready) != nil || ready.PID <= 0 {
		os.Exit(3)
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"pid": ready.PID, "lock": filepath.Join(c.lease.root, "locks", c.lease.key+".lock")})
	for {
		time.Sleep(time.Hour)
	}
}

func TestSessionParentCrashKeepsWriterExclusive(t *testing.T) {
	// Both an ordinary inherited descriptor and an unverified launcher that
	// deliberately closes it must block a second writer after parent SIGKILL.
	for _, mode := range []string{"orphan", "drop-lock"} {
		t.Run(mode, func(t *testing.T) {
			agent, path := sessionFixture(t)
			exe, err := os.Executable()
			require.NoError(t, err)
			cmd := exec.Command(exe, "-test.run=^TestSessionOwnerProcess$", "--")
			cmd.Env = append(os.Environ(), "MOGU_SESSION_OWNER_HELPER=1", "MOGU_SESSION_AGENT="+agent, "MOGU_SESSION_PATH="+path, "MOGU_LEASE_BACKEND="+mode)
			out, err := cmd.StdoutPipe()
			require.NoError(t, err)
			cmd.Stderr = os.Stderr
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
			type result struct {
				PID  int
				Lock string
			}
			ch := make(chan result, 1)
			go func() { var r result; _ = json.NewDecoder(bufio.NewReader(out)).Decode(&r); ch <- r }()
			var child result
			select {
			case child = <-ch:
			case <-time.After(5 * time.Second):
				t.Fatal("owner did not start")
			}
			require.That(t, child.PID > 0, "missing child PID")
			defer syscall.Kill(child.PID, syscall.SIGKILL)
			if err = cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			_ = cmd.Wait()
			require.That(t, processLive(child.PID), "fixture writer did not survive its parent")
			f, e := lockSessionFile(child.Lock, false)
			if mode == "orphan" {
				if f != nil {
					f.Close()
				}
				require.Thatf(t, lockContended(e), "actual writer lost inherited OS lock: %v", e)
			} else {
				require.Thatf(t, e == nil, "fixture did not release inherited lock: %v", e)
				f.Close()
			}
			expectSessionBusy(t, agent, path)
			_ = syscall.Kill(child.PID, syscall.SIGKILL)
			deadline := time.Now().Add(3 * time.Second)
			for processLive(child.PID) && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			before, err := os.Stat(child.Lock)
			require.NoError(t, err)
			waitSessionRecovery(t, agent, path)
			next, err := AcquireSession(agent, path)
			require.NoError(t, err)
			defer next.Close()
			after, err := os.Stat(child.Lock)
			require.That(t, err == nil && os.SameFile(before, after), "recovery replaced the stable lock inode")
		})
	}
}
