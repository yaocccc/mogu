//go:build unix

package pi

import (
	"os"
	"path/filepath"
	"testing"

	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
)

func TestR5IdleProofIsNotAnExternalOwner(t *testing.T) {
	// Create the alias only after the proof has verified the sole native link.
	f := setup(t)
	proof, err := f.d.AcquireIdle(t.Context(), f.k)
	if err != nil {
		t.Fatal(err)
	}
	defer proof.Close()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Link(f.file, alias); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{f.file, alias} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			status, err := rpc.ProbeSession(f.d.cfg.AgentDir, path)
			if err != nil || status.Busy {
				t.Fatalf("local observation shown as owner: %+v, %v", status, err)
			}
			if writer, err := rpc.AcquireSession(f.d.cfg.AgentDir, path); err == nil {
				writer.Close()
				t.Fatal("display hint granted a writer")
			}
		})
	}
	if err := proof.Close(); err != nil {
		t.Fatal(err)
	}
	if status, err := rpc.ProbeSession(f.d.cfg.AgentDir, f.file); err != nil || status.Busy {
		t.Fatal(status, err)
	}
}
