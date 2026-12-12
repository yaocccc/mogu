//go:build unix

package pi

import (
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/require"
	"os"
	"testing"
)

func TestIdleProofExcludesWriterThroughObservation(t *testing.T) {
	f := setup(t)
	w, err := rpc.AcquireSession(f.d.cfg.AgentDir, f.file)
	require.NoError(t, err)
	if _, err = f.d.AcquireIdle(t.Context(), f.k); err == nil {
		t.Fatal("held writer certified")
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	p, err := f.d.AcquireIdle(t.Context(), f.k)
	require.NoError(t, err)
	if _, err = rpc.AcquireSession(f.d.cfg.AgentDir, f.file); err == nil {
		t.Fatal("writer entered under proof")
	}
	if err = p.Check(); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(f.file, os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	if _, err = file.WriteString("\n"); err != nil {
		t.Fatal(err)
	}
	file.Close()
	require.That(t, p.Check() != nil, "stale observation")
	if err = p.Close(); err != nil {
		t.Fatal(err)
	}
	w, err = rpc.AcquireSession(f.d.cfg.AgentDir, f.file)
	require.NoError(t, err)
	w.Close()
}
