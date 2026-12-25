//go:build !linux

package agy

import (
	"os"
	"runtime"
	"testing"
	"time"
)

func waitPipeDrained(t *testing.T, _ *os.File, c *client, prevFrame uint64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if c.frameSeqNow() > prevFrame {
			return
		}
		runtime.Gosched()
	}
	t.Fatal("timed out waiting for frameSeq advance")
}
