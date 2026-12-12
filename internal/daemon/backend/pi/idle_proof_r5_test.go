//go:build unix

package pi

import (
	"os"
	"path/filepath"
	"testing"

	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/require"
)

func TestR5IdleProofIsNotAnExternalOwner(t *testing.T) {
	// Create the alias only after the proof has verified the sole native link.
	f := setup(t)
	proof, err := f.d.AcquireIdle(t.Context(), f.k)
	require.NoError(t, err)
	defer proof.Close()
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Link(f.file, alias))
	for _, path := range []string{f.file, alias} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			status, err := rpc.ProbeSession(f.d.cfg.AgentDir, path)
			require.Thatf(t, err == nil && !status.Busy, "local observation shown as owner: %+v, %v", status, err)
			if writer, err := rpc.AcquireSession(f.d.cfg.AgentDir, path); err == nil {
				writer.Close()
				t.Fatal("display hint granted a writer")
			}
		})
	}
	require.NoError(t, proof.Close())
	if status, err := rpc.ProbeSession(f.d.cfg.AgentDir, f.file); err != nil || status.Busy {
		t.Fatal(status, err)
	}
}
