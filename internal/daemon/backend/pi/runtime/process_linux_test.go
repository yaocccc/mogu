//go:build linux

package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
	"golang.org/x/sys/unix"
)

func TestProcessLiveDuringReap(t *testing.T) {
	for range 32 {
		child := exec.Command("/bin/true")
		require.NoError(t, child.Start())
		pid := child.Process.Pid
		// Observe exit without reaping so only the reap races processLive.
		var err error
		for {
			err = unix.Waitid(unix.P_PID, pid, &unix.Siginfo{}, unix.WEXITED|unix.WNOWAIT, nil)
			if err != unix.EINTR {
				break
			}
		}
		done := make(chan error, 1)
		go func() { done <- child.Wait() }()
		live := processLive(pid)
		waitErr := <-done
		require.NoError(t, err)
		require.NoError(t, waitErr)
		require.Thatf(t, !live, "exited child %d reported live during reap", pid)
	}
}

func shortExitGrace(t *testing.T) {
	t.Helper()
	oldExit, oldDrain := writerExitGrace, stdoutDrainGrace
	writerExitGrace, stdoutDrainGrace = 200*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() {
		writerExitGrace, stdoutDrainGrace = oldExit, oldDrain
	})
}

func TestLauncherExitBoundsPendingRPC(t *testing.T) {
	shortExitGrace(t)
	for _, n := range []int{1, eventQueueLimit + 2} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			c := testClient(t, "normal")
			// Hold the same write end a detached descendant would inherit.
			// This leaves no process to find or signal after the launcher exits.
			held, err := os.OpenFile(fmt.Sprintf("/proc/%d/fd/1", c.PID()), os.O_WRONLY, 0)
			require.NoError(t, err)
			defer held.Close()
			failed := make(chan error, 1)
			go func() {
				_, err := c.Call(context.Background(), map[string]any{"type": "exit_without_reply", "value": n})
				failed <- err
			}()
			select {
			case <-c.done:
			case <-time.After(5 * time.Second):
				t.Fatal("launcher did not exit")
			}
			select {
			case err = <-failed:
				require.That(t, err != nil && strings.Contains(err.Error(), "stdout"), err)
			case <-time.After(4 * time.Second):
				t.Fatal("pending RPC remained blocked after process exit")
			}
			timer := time.After(3 * time.Second)
			for i := 0; ; i++ {
				select {
				case e, ok := <-c.Events():
					if !ok {
						require.That(t, i == n+1 && c.Err() != nil && c.Err().Error() == err.Error(), "terminal state lost", i, c.Err())
						return
					}
					if i == n {
						require.That(t, e.Err != nil && e.Err.Error() == err.Error(), "missing final error", e)
						continue
					}
					var event struct{ Index int }
					require.That(t, e.Err == nil && json.Unmarshal(e.Data, &event) == nil && event.Index == i, "lost final event", i)
				case <-timer:
					t.Fatal("event stream remained open")
				}
			}
		})
	}
}

func TestFinalReplyWithHeldStderr(t *testing.T) {
	shortExitGrace(t)
	c := testClient(t, "once")
	held, err := os.OpenFile(fmt.Sprintf("/proc/%d/fd/2", c.PID()), os.O_WRONLY, 0)
	require.NoError(t, err)
	defer held.Close()
	raw, err := c.Call(t.Context(), map[string]any{"type": "echo", "value": "last"})
	require.That(t, err == nil && strings.Contains(string(raw), "last"), "lost final reply", err)
	select {
	case e := <-c.Events():
		require.That(t, e.Err != nil && e.Err.Error() == "pi stdout closed", "misdiagnosed held stderr", e.Err)
	case <-time.After(4 * time.Second):
		t.Fatal("held stderr blocked the terminal event")
	}
}

func TestDescendantHelper(t *testing.T) {
	if os.Getenv("MOGU_DESCENDANT_TEST") == "" {
		return
	}
	exe, _ := os.Executable()
	cmd := exec.Command(exe, "-test.run=^TestRPCChild$", "--")
	cmd.Env = append(os.Environ(), "MOGU_RPC_TEST_CHILD=blocked")
	if err := cmd.Start(); err != nil {
		os.Exit(5)
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "descendant", "pid": cmd.Process.Pid})
	for {
		time.Sleep(time.Hour)
	}
}
func TestCloseReclaimsDescendants(t *testing.T) {
	t.Setenv("MOGU_DESCENDANT_TEST", "1")
	exe, _ := os.Executable()
	c, err := Start(Config{NoSession: true, Bin: exe, Args: []string{"-test.run=^TestDescendantHelper$", "--"}})
	require.NoError(t, err)
	defer c.Close()
	var pid int
	select {
	case event := <-c.Events():
		var v struct{ PID int }
		require.NoError(t, json.Unmarshal(event.Data, &v))
		pid = v.PID
	case <-time.After(5 * time.Second):
		t.Fatal("no descendant event")
	}
	require.That(t, pid > 0, "invalid descendant PID")
	require.NoError(t, c.Close())
	deadline := time.Now().Add(2 * time.Second)
	for {
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if os.IsNotExist(err) || errors.Is(err, syscall.ESRCH) {
			break
		}
		require.NoError(t, err)
		_, suffix, _ := strings.Cut(string(data), ") ")
		if strings.HasPrefix(suffix, "Z ") {
			break
		}
		require.That(t, !time.Now().After(deadline), "live descendant after Close")
		time.Sleep(10 * time.Millisecond)
	}
}

// descendantFixture starts a process this package does not own, with one child.
func descendantFixture(t *testing.T) (*exec.Cmd, int) {
	t.Helper()
	t.Setenv("MOGU_DESCENDANT_TEST", "1")
	exe, _ := os.Executable()
	parent := exec.Command(exe, "-test.run=^TestDescendantHelper$", "--")
	out, err := parent.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, parent.Start())
	var v struct{ PID int }
	t.Cleanup(func() {
		_ = parent.Process.Kill()
		_ = parent.Wait()
		if v.PID > 0 {
			_ = syscall.Kill(v.PID, syscall.SIGKILL)
		}
	})
	err = json.NewDecoder(out).Decode(&v)
	require.Thatf(t, err == nil && v.PID > 0, "descendant fixture: %+v %v", v, err)
	return parent, v.PID
}

// A reaped launcher's PID can be recycled. Close, however late, must not treat
// the children of whatever now carries that PID as Pi descendants.
func TestCloseSparesRecycledLauncherPID(t *testing.T) {
	unrelated, child := descendantFixture(t)
	c := &Client{cmd: unrelated, stdin: locallyClosedPipe{}, stdout: locallyClosedPipe{}, done: make(chan struct{}), stop: make(chan struct{}), writeDone: make(chan struct{}), closeDone: make(chan struct{})}
	close(c.done) // The launcher this client started was reaped long ago,
	close(c.writeDone)
	c.killOnce.Do(func() {}) // and its group was signalled at that time.
	require.NoError(t, c.Close())
	require.That(t, processLive(child) && processLive(unrelated.Process.Pid), "Close killed the tree of a process that reused the launcher PID")
}

func TestCaptureDescendantsRequiresLauncherIdentity(t *testing.T) {
	parent, child := descendantFixture(t)
	pid := parent.Process.Pid
	birth := processBirth(pid)
	got, err := captureDescendants(pid, birth)
	require.Thatf(t, err == nil && got[child] != "", "verified launcher lost its descendant: %v %v", got, err)
	for name, stale := range map[string]string{"unknown": "", "recycled": "proc:previous-boot:1"} {
		got, err := captureDescendants(pid, stale)
		require.Thatf(t, err != nil && !errors.Is(err, errLauncherExited) && len(got) == 0, "%s launcher identity selected cleanup targets: %v %v", name, got, err)
	}
	_ = parent.Process.Kill()
	_ = parent.Wait()
	got, err = captureDescendants(pid, birth)
	require.Thatf(t, errors.Is(err, errLauncherExited) && len(got) == 0, "exited launcher: %v %v", got, err)
	require.That(t, processLive(child), "inspection signalled a process")
}

func TestCleanupRefusesUnverifiedDescendant(t *testing.T) {
	// The fixture owns this process. An empty recorded identity must not
	// act as a wildcard for the process currently occupying the PID.
	_, child := descendantFixture(t)
	for _, birth := range []string{"", "proc:previous-boot:1"} {
		require.That(t, !sameProcess(child, birth), "unverified identity matched a live process")
		err := finishDescendants(map[int]string{child: birth})
		require.Thatf(t, err != nil && processLive(child), "unverified target was signalled or cleanup was confirmed: %v", err)
	}
}

func TestLateChildLauncher(t *testing.T) {
	path := os.Getenv("MOGU_TEST_LATE_CHILD")
	if path == "" {
		return
	}
	_, _ = fmt.Fprintln(os.Stdout, `{"type":"ready"}`)
	_, _ = io.Copy(io.Discard, os.Stdin) // spawn only after shutdown starts
	exe, _ := os.Executable()
	child := exec.Command(exe, "-test.run=^TestRPCChild$", "--")
	child.Env = append(os.Environ(), "MOGU_RPC_TEST_CHILD=blocked")
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if child.Start() != nil {
		os.Exit(4)
	}
	pid := child.Process.Pid
	if os.WriteFile(path, []byte(fmt.Sprintf("%d %s", pid, processBirth(pid))), 0600) != nil {
		_ = child.Process.Kill()
		os.Exit(5)
	}
	os.Exit(0)
}

func TestLateDetachedChildPreventsFalseClose(t *testing.T) {
	t.Run("writer", func(t *testing.T) { lateDetachedChild(t, false) })
	t.Run("preview", func(t *testing.T) { lateDetachedChild(t, true) })
}

func lateDetachedChild(t *testing.T, preview bool) {
	agent, file := sessionFixture(t)
	other := sessionClient(t, agent, file+".other", "plain")
	late := filepath.Join(agent, "late")
	t.Setenv("MOGU_TEST_LATE_CHILD", late)
	exe, _ := os.Executable()
	if preview {
		file = ""
	}
	c, err := Start(Config{Bin: exe, AgentDir: agent, SessionFile: file, NoSession: preview, Args: []string{"-test.run=^TestLateChildLauncher$", "--"}})
	require.NoError(t, err)
	defer c.Close()
	select {
	case e := <-c.Events():
		require.That(t, strings.Contains(string(e.Data), "ready"))
	case <-time.After(5 * time.Second):
		t.Fatal("no ready event")
	}
	err = c.Close()
	data, readErr := os.ReadFile(late)
	require.NoError(t, readErr)
	var pid int
	var birth string
	_, readErr = fmt.Sscanf(string(data), "%d %s", &pid, &birth)
	require.NoError(t, readErr)
	if sameProcess(pid, birth) {
		defer stopDescendant(pid, birth)
		t.Fatalf("late child still running after close, result %v", err)
	}
	require.NoError(t, err)
	require.That(t, processLive(other.PID()), "cleaning one writer stopped another")
	require.NoError(t, other.Close())
}

func TestWriterReadinessRequiresExplicitExecFailure(t *testing.T) {
	for n := 0; n < 4; n++ {
		_, err := readWriterPID(strings.NewReader(strings.Repeat("\x00", n)))
		require.That(t, errors.Is(err, errWriterStartUnknown), n, err)
	}
	_, err := readWriterPID(strings.NewReader("\x00\x00\x00\x00"))
	require.That(t, err != nil && !errors.Is(err, errWriterStartUnknown), err)
}

func TestWriterLostReadinessKeepsReservation(t *testing.T) {
	old := writerReadyTimeout
	writerReadyTimeout = -time.Second // lose even a buffered readiness frame
	t.Cleanup(func() { writerReadyTimeout = old })
	agent, file := sessionFixture(t)
	// Write only on stdin EOF. A readiness timeout must neither unlink the
	// empty file under this writer nor kill the supervisor before it reaps it.
	bin := filepath.Join(agent, "writer")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nread line || :\ntest -f \"$4\" && echo native > \"$4\"\n"), 0700))
	c, err := Start(Config{Bin: bin, AgentDir: agent, SessionFile: file})
	if c != nil {
		require.NoError(t, c.Close())
	}
	require.That(t, errors.Is(err, errWriterStartUnknown) && c != nil && c.Reaped(), err)
	data, err := os.ReadFile(file)
	require.That(t, err == nil && string(data) == "native\n", err, string(data))
}

func TestWriterExecFailureReleasesReservation(t *testing.T) {
	agent, file := sessionFixture(t)
	bin := filepath.Join(agent, "unstartable")
	require.NoError(t, os.WriteFile(bin, []byte("#!/nonexistent/mogu-test-interpreter\n"), 0700))
	if c, err := Start(Config{Bin: bin, AgentDir: agent, SessionFile: file}); err == nil {
		c.Close()
		t.Fatal("an unstartable writer was reported ready")
	}
	_, err := os.Stat(file)
	require.That(t, errors.Is(err, os.ErrNotExist), "failed exec kept its reservation")
}
