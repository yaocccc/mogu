//go:build unix

package codex

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDirectoryTrustRequiresRegisteredOwner(t *testing.T) {
	d := setup(t).d
	wrapper := struct{ *Driver }{d}
	require.That(t, d.DirectoryTrustScope(d) == "codex", "native driver did not opt into codex scope")
	require.That(t, wrapper.DirectoryTrustScope(wrapper) == "", "wrapper inherited directory trust scope")
	var nilDriver *Driver
	require.That(t, nilDriver.DirectoryTrustScope(nilDriver) == "", "nil driver opted in")
	_, isLegacy := any(d).(interface{ SupportsDirectoryTrust(driver.Driver) bool })
	require.That(t, !isLegacy, "codex driver must use scoped directory trust")
}
