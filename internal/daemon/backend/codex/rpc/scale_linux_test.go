//go:build linux

package rpc

import (
	"errors"
	"syscall"
	"testing"
	"time"
)

func TestMultiBackendPendingRPCReclamation(t *testing.T) {
	p := sandbox(t)
	p.open(t)
	c := p.c
	pid := c.cmd.Process.Pid
	type outcome struct {
		written bool
		err     error
	}
	done := make(chan outcome, maxPending)
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for i := range maxPending {
		written := make(chan struct{})
		go func() {
			ok, err := c.CallWritten(t.Context(), "fixture/hold", i, nil, written)
			done <- outcome{ok, err}
		}()
		select {
		case <-written:
		case <-deadline.C:
			t.Fatal("held RPCs did not reach native pipe")
		}
	}
	if ok, err := c.Call(t.Context(), "fixture/hold", "overflow", nil); ok || !errors.Is(err, ErrLimit) {
		t.Fatal(ok, err)
	}
	c.mu.Lock()
	n := len(c.pending)
	c.mu.Unlock()
	if n != maxPending {
		t.Fatal(n)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	for range maxPending {
		select {
		case r := <-done:
			if !r.written || !errors.Is(r.err, ErrUnknown) {
				t.Fatal(r)
			}
		case <-deadline.C:
			t.Fatal("pending RPC leaked after writer closed")
		}
	}
	c.mu.Lock()
	n = len(c.pending)
	c.mu.Unlock()
	if n != 0 || !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		t.Fatal("process or pending entry survived close", pid, n)
	}
	t.Logf("native pending %d→0; overflow not written; child reaped", maxPending)
}
