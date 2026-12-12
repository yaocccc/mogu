//go:build unix

package native

import (
	"errors"
	"os"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func TestUnpublishedWriterLeaseRollsBackMarker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s, k := scopeForTest(t)
	injected := errors.New("verification failed")
	_, err := s.acquire(k, false, func(l *Lease) error {
		if st, err := l.f.Stat(); err != nil || st.Size() != 1 {
			t.Fatalf("fault before marker: %v", err)
		}
		if _, err := s.AcquireIdle(k); !errors.Is(err, driver.ErrBusy) {
			t.Fatal("lost flock", err)
		}
		return injected
	})
	if !errors.Is(err, injected) {
		t.Fatal(err)
	}
	l, err := s.Acquire(k)
	if err != nil {
		t.Fatal("stranded writer marker", err)
	}
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestIdleProofDoesNotClaimWriter(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s, k := scopeForTest(t)
	proof, err := s.AcquireIdle(k)
	if err != nil {
		t.Fatal(err)
	}
	defer proof.Close()
	if err = proof.Check(); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Acquire(k); !errors.Is(err, driver.ErrBusy) {
		t.Fatal("writer not excluded", err)
	}
	if st, err := os.Stat(proof.path); err != nil || st.Size() != 0 {
		t.Fatal("probe left writer marker", err)
	}
	// Replacing the lock inode invalidates the observation. Releasing it
	// must not clear someone else's dirty writer marker.
	if err = os.Rename(proof.path, proof.path+".old"); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(proof.path, []byte{1}, 0600); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(proof.Check(), ErrOwnership) {
		t.Fatal("replaced proof usable")
	}
	if err = proof.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AcquireIdle(k); !errors.Is(err, ErrOwnership) {
		t.Fatal("probe accepted unclean writer", err)
	}
}
