//go:build linux

package agy

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/yaocccc/mogu/internal/require"
)

func TestProcessGroupReapsDescendantHoldingStdoutAndLock(t *testing.T) {
	p := newSandboxPeer(t)

	var prev int32
	require.NoError(t, unix.Prctl(unix.PR_GET_CHILD_SUBREAPER, uintptr(unsafe.Pointer(&prev)), 0, 0, 0))
	require.NoError(t, unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0))
	t.Cleanup(func() {
		if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, uintptr(prev), 0, 0, 0); err != nil {
			t.Error(err)
		}
	})

	p.open(t)
	var child struct {
		PID   int    `json:"pid"`
		Lease string `json:"lease"`
	}
	_, err := p.c.Call(t.Context(), "fixture/spawnHeldChild", nil, &child)
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = p.c.Close()
		until := time.Now().Add(3 * time.Second)
		for {
			n, err := unix.Wait4(child.PID, nil, unix.WNOHANG, nil)
			if n == child.PID || errors.Is(err, syscall.ECHILD) {
				return
			}
			if (err != nil && err != unix.EINTR) || time.Now().After(until) {
				t.Errorf("reap grandchild %d: %v", child.PID, err)
				return
			}
			time.Sleep(time.Millisecond)
		}
	})

	lockFile, err := os.Open(child.Lease)
	require.NoError(t, err)
	defer lockFile.Close()
	err = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	require.That(t, errors.Is(err, syscall.EWOULDBLOCK), "descendant must hold lock before Close", err)

	// Hold stdout open in the parent test process too so EOF alone could not trigger cleanup.
	heldOut, err := os.OpenFile(fmt.Sprintf("/proc/%d/fd/1", p.c.cmd.Process.Pid), os.O_WRONLY, 0)
	require.NoError(t, err)
	defer heldOut.Close()

	require.NoError(t, p.c.Close())
	// Idempotent second Close.
	require.NoError(t, p.c.Close())

	deadline := time.Now().Add(3 * time.Second)
	for {
		err = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
			break
		}
		require.That(t, errors.Is(err, syscall.EWOULDBLOCK) && !time.Now().After(deadline), "descendant retained lock after Close", err)
		time.Sleep(time.Millisecond)
	}
}
