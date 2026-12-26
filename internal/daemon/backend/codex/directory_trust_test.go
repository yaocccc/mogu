//go:build unix

package codex

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestDirectoryTrustRequiresRegisteredOwner(t *testing.T) {
	t.Parallel()
	d := setup(t).d
	wrapper := struct{ *Driver }{d}
	require.That(t, d.SupportsDirectoryTrust(d), "native driver did not opt in")
	require.That(t, !wrapper.SupportsDirectoryTrust(wrapper), "wrapper inherited directory trust")
}
