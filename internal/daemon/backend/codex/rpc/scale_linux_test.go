//go:build linux

package rpc

import (
	"errors"
	"syscall"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendPendingRPCReclamation(t *testing.T) {
	t.Parallel()
	p := sandbox(t)
	p.open(t)
	c := p.c
	pid := c.conn.PID()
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
	ok, err := c.Call(t.Context(), "fixture/hold", "overflow", nil)
	require.That(t, !ok && errors.Is(err, ErrLimit), ok, err)
	c.mu.Lock()
	n := len(c.pending)
	c.mu.Unlock()
	require.That(t, n == maxPending, n)
	require.NoError(t, c.Close())
	for range maxPending {
		select {
		case r := <-done:
			require.That(t, r.written && errors.Is(r.err, ErrUnknown), r)
		case <-deadline.C:
			t.Fatal("pending RPC leaked after writer closed")
		}
	}
	c.mu.Lock()
	n = len(c.pending)
	c.mu.Unlock()
	require.That(t, n == 0 && errors.Is(syscall.Kill(pid, 0), syscall.ESRCH), "process or pending entry survived close", pid, n)
	t.Logf("native pending %d→0; overflow not written; child reaped", maxPending)
}
