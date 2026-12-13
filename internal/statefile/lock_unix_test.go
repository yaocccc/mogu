//go:build unix && !aix

package statefile

import (
	"errors"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestLockForReportsContention(t *testing.T) {
	open := func(path string) *os.File {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	first := open(t.TempDir() + "/projects.json.lock")
	second := open(first.Name())
	if err := LockFor(first, 0); err != nil {
		t.Fatal(err)
	}
	if err := LockFor(second, time.Millisecond); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatalf("contended lock returned %v", err)
	}
}
