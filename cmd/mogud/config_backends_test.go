package main

import (
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"os"
	"path/filepath"
	"testing"
)

func TestMultiBackendConfigStrict(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, proto.DaemonConfigFile)
	write := func(data string) {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte(data), 0600))
	}
	for _, s := range []string{`{"backends":null}`, `{"backends":[],"Backends":[]}`, `{"backends":[{"id":"x","driver":"pi","env":{"PI_BIN":"x"}}]}`, `{"handoff":{"maxBytes":0}}`, `{"handoff":{"maxBytes":null}}`, `{"handoff":{"maxBytes":17000000}}`} {
		write(s)
		if _, err := loadConfig(dir); err == nil {
			t.Error("accepted", s)
		}
	}
	write(`{"backends":[],"handoff":{"maxBytes":8192}}`)
	c, err := loadConfig(dir)
	require.That(t, err == nil && c.Backends != nil && len(c.Backends) == 0 && *c.Handoff.MaxBytes == 8192, c, err)
	write(`{"backends":[{"id":"cx","driver":"codex","enabled":true,"bin":"codex"}],"defaultBackend":"cx"}`)
	c, err = loadConfig(dir)
	require.That(t, err == nil && c.DefaultBackend == "cx" && len(c.Backends) == 1 && c.Backends[0].Enabled, c, err)
}
