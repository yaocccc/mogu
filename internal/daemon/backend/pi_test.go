package backend

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

type stubDriver struct{ driver.Driver }

func TestCheckPiSafeTypeAssertion(t *testing.T) {
	var typedNil *pi.Driver
	for _, d := range []driver.Driver{nil, typedNil, stubDriver{}} {
		ok, reason := checkPi(d)
		require.Thatf(t, !ok && reason == "Pi storage unavailable", "checkPi(%T) = (%v, %q)", d, ok, reason)
	}

	root := t.TempDir()
	missing := filepath.Join(root, "not-yet")
	d, err := pi.New(pi.Config{AgentDir: missing})
	require.NoError(t, err)
	ok, reason := checkPi(d)
	require.Thatf(t, ok && reason != "", "missing dir: (%v, %q)", ok, reason)

	file := filepath.Join(root, "regular")
	require.NoError(t, os.WriteFile(file, nil, 0600))
	dFile, err := pi.New(pi.Config{AgentDir: file})
	require.NoError(t, err)
	ok, reason = checkPi(dFile)
	require.Thatf(t, !ok && reason == "Pi storage unavailable", "regular file: (%v, %q)", ok, reason)

	dReady, err := pi.New(pi.Config{AgentDir: root})
	require.NoError(t, err)
	ok, reason = checkPi(dReady)
	require.Thatf(t, ok && reason == "", "ready dir: (%v, %q)", ok, reason)
}
