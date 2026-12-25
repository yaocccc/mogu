//go:build linux

package agy

import (
	"os"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func waitPipeDrained(t *testing.T, r *os.File, _ *client, _ uint64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		n, err := unix.IoctlGetInt(int(r.Fd()), unix.TIOCINQ)
		if err != nil {
			t.Fatalf("TIOCINQ: %v", err)
		}
		if n == 0 {
			return
		}
		runtime.Gosched()
	}
	t.Fatal("timed out waiting for pipe TIOCINQ == 0")
}
