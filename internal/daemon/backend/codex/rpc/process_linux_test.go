//go:build linux

package rpc

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The fixture's child inherits stdout and a file lock. EOF would hang after
// leader exit. Assert actual lock release, not just a signalled process ID.
func TestLeaderExitReleasesDescendant(t *testing.T) {
	p := sandbox(t)
	// Adopt and reap precisely our fixture grandchild, even in containers whose
	// PID 1 doesn't reap orphans. Don't change another test process's settings.
	var prev int32
	if err := unix.Prctl(unix.PR_GET_CHILD_SUBREAPER, uintptr(unsafe.Pointer(&prev)), 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, uintptr(prev), 0, 0, 0); err != nil {
			t.Error(err)
		}
	})
	lock, err := os.Create(filepath.Join(p.cfg.Home, "lease"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	p.cfg.Bin = filepath.Join(p.cfg.Dir, "fake")
	if err = os.WriteFile(p.cfg.Bin, []byte(`#!/usr/bin/python3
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
`), 0700); err != nil {
		t.Fatal(err)
	}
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
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatal("child must hold lease before leader exit", err)
	}
	w, e := p.c.Call(t.Context(), "exit", nil, nil)
	if !w || !errors.Is(e, ErrUnknown) {
		t.Fatal(w, e)
	}
	if err = p.c.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			t.Fatal("group member retained lease", err)
		}
		time.Sleep(time.Millisecond)
	}
}
