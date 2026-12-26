//go:build linux

package rpc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/yaocccc/mogu/internal/daemon/backend/procutil"
	"github.com/yaocccc/mogu/internal/require"
)

func TestNaturalExitWithHeldStdout(t *testing.T) {
	t.Parallel()
	p := sandbox(t)
	p.open(t)
	held, err := os.OpenFile(fmt.Sprintf("/proc/%d/fd/1", p.c.conn.PID()), os.O_WRONLY, 0)
	require.NoError(t, err)
	defer held.Close()
	checkExitTail(t, p.c)
}

func TestNaturalExitStopsNewWritesDuringDrain(t *testing.T) {
	t.Parallel()
	p := sandbox(t)
	p.open(t)
	pid := p.c.conn.PID()
	// A helper can inherit both sides. A successful new write would then
	// reach it after the actual server exited.
	for fd, flag := range []int{os.O_RDONLY, os.O_WRONLY} {
		held, err := os.OpenFile(fmt.Sprintf("/proc/%d/fd/%d", pid, fd), flag, 0)
		require.NoError(t, err)
		defer held.Close()
	}
	p.call(t, "fixture/final", nil)
	require.NoError(t, procutil.ObserveExit(p.c.conn.PID(), p.c.conn.Done()))
	deadline := time.Now().Add(500 * time.Millisecond)
	for p.c.Err() == nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	written, err := p.c.Call(ctx, "fixture/hold", nil, nil)
	require.That(t, !written && errors.Is(err, ErrClosed), "wrote to inherited stdin", written, err)
}

// The fixture's child inherits stdout and a file lock. EOF would hang after
// leader exit. Assert actual lock release, not just a signalled process ID.
func TestLeaderExitReleasesDescendant(t *testing.T) {
	p := sandbox(t)
	// Adopt and reap precisely our fixture grandchild, even in containers whose
	// PID 1 doesn't reap orphans. Don't change another test process's settings.
	var prev int32
	require.NoError(t, unix.Prctl(unix.PR_GET_CHILD_SUBREAPER, uintptr(unsafe.Pointer(&prev)), 0, 0, 0))
	require.NoError(t, unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0))
	t.Cleanup(func() {
		if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, uintptr(prev), 0, 0, 0); err != nil {
			t.Error(err)
		}
	})
	lock, err := os.Create(filepath.Join(p.cfg.Home, "lease"))
	require.NoError(t, err)
	defer lock.Close()
	p.cfg.Bin = filepath.Join(p.cfg.Dir, "fake")
	require.NoError(t, os.WriteFile(p.cfg.Bin, []byte(`#!/usr/bin/python3
import fcntl,json,os,signal,sys
for line in sys.stdin:
 f=json.loads(line);m=f['method']
 if m=='initialize': r={'userAgent':'test','codexHome':os.environ['CODEX_HOME']}
 elif m=='initialized': continue
 elif m=='fork':
  rd,wr=os.pipe()
  child=os.fork()
  if child==0:
   os.close(rd);fd=open(os.environ['CODEX_HOME']+'/lease','r');fcntl.flock(fd,fcntl.LOCK_EX);os.write(wr,b'x');signal.pause();os._exit(0)
  os.close(wr);assert os.read(rd,1)==b'x';os.close(rd);r={'pid':child}
 else: os._exit(0)
 print(json.dumps({'id':f['id'],'result':r}),flush=True)
`), 0700))
	p.open(t)
	child := int(p.call(t, "fork", nil)["pid"].(float64))
	t.Cleanup(func() {
		_ = p.c.Close()
		until := time.Now().Add(3 * time.Second)
		for {
			n, err := unix.Wait4(child, nil, unix.WNOHANG, nil)
			if n == child {
				return
			}
			if (err != nil && err != unix.EINTR) || time.Now().After(until) {
				t.Errorf("reap fixture child: %v", err)
				return
			}
			time.Sleep(time.Millisecond)
		}
	})
	err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	require.That(t, errors.Is(err, syscall.EWOULDBLOCK), "child must hold lease before leader exit", err)
	w, e := p.c.Call(t.Context(), "exit", nil, nil)
	require.That(t, w && errors.Is(e, ErrUnknown), w, e)
	require.NoError(t, p.c.Close())
	deadline := time.Now().Add(3 * time.Second)
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		require.That(t, errors.Is(err, syscall.EWOULDBLOCK) && !time.Now().After(deadline), "group member retained lease", err)
		time.Sleep(time.Millisecond)
	}
}
