//go:build unix

package pi

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestIdleProofDetectsNewAlias(t *testing.T) {
	// Create the alias only after the proof has verified the sole native link.
	f := setup(t)
	proof, err := f.d.AcquireIdle(t.Context(), f.k)
	require.NoError(t, err)
	defer proof.Close()
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Link(f.file, alias))
	require.That(t, proof.Check() != nil, "accepted a new alias under an idle proof")
	if _, err := f.d.AcquireIdle(t.Context(), f.k); err == nil {
		t.Fatal("certified file with multiple links")
	}
}
