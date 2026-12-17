//go:build unix

package pi

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestIdleProofTracksFileVersionAndLiveBinding(t *testing.T) {
	f := setup(t)
	p, err := f.d.AcquireIdle(t.Context(), f.k)
	require.NoError(t, err)
	defer p.Close()
	require.NoError(t, p.Check())
	file, err := os.OpenFile(f.file, os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	_, err = file.WriteString("\n")
	require.NoError(t, err)
	require.NoError(t, file.Close())
	require.That(t, errors.Is(p.Check(), driver.ErrHistory), "stale observation")
	require.NoError(t, p.Close())
	require.That(t, p.Check() != nil, "accepted a closed proof")

	p, err = f.d.AcquireIdle(t.Context(), f.k)
	require.NoError(t, err)
	defer p.Close()
	b := f.resume(t, t.Context())
	defer b.Close()
	require.That(t, errors.Is(p.Check(), driver.ErrBusy), "live binding left proof valid")
	_, err = f.d.AcquireIdle(t.Context(), f.k)
	require.That(t, errors.Is(err, driver.ErrBusy), "live binding certified idle", err)
}

func TestPiSessionIgnoresInaccessibleLegacyRegistry(t *testing.T) {
	f := setup(t)
	// A plain file in place of the old directory prevents traversing it even
	// in privileged test environments. Nothing may replace or remove it.
	legacy := filepath.Join(f.root, ".config", "mogu", "locks")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0700))
	require.NoError(t, os.WriteFile(legacy, []byte("legacy"), 0600))
	for _, key := range []*driver.NativeKey{&f.k, nil} {
		b, err := f.d.Open(t.Context(), driver.OpenRequest{CWD: f.cwd, Resume: key, Epoch: 1})
		require.NoError(t, err)
		require.NoError(t, b.Close())
	}
	proof, err := f.d.AcquireIdle(t.Context(), f.k)
	require.NoError(t, err)
	require.NoError(t, proof.Check())
	require.NoError(t, proof.Close())
	raw, err := os.ReadFile(legacy)
	require.That(t, err == nil && string(raw) == "legacy", "legacy registry changed", err)
}

func TestIdleProofDetectsNewAlias(t *testing.T) {
	// Create the alias only after the proof has verified the sole native link.
	f := setup(t)
	proof, err := f.d.AcquireIdle(t.Context(), f.k)
	require.NoError(t, err)
	defer proof.Close()
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Link(f.file, alias))
	require.That(t, proof.Check() != nil, "accepted a new alias under an idle proof")
	_, err = f.d.AcquireIdle(t.Context(), f.k)
	require.That(t, err != nil, "certified file with multiple links")
}
