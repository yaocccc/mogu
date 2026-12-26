//go:build unix

package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestAgyDeletionHandleSelection(t *testing.T) {
	t.Parallel()
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	root := filepath.Join(home, ".gemini", "antigravity-cli")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "conversations"), 0700))
	bin := filepath.Join(home, "fake")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nexit 1\n"), 0700))
	cfg := Config{BackendConfigs: []BackendConfig{{ID: "owner", Driver: "agy", Enabled: true, Root: root, Bin: bin}}}
	reg, err := configureBackends(&cfg)
	require.NoError(t, err)
	i, err := reg.Writer("owner")
	require.NoError(t, err)
	key := driver.NativeKey{Kind: i.Kind, Namespace: i.Driver.Namespace(), ID: "ae0c4e29-f0a8-48f7-9870-e748da11e41c"}
	path := filepath.Join(root, "conversations", key.ID+".db")
	require.NoError(t, os.WriteFile(path, []byte("selected"), 0600))
	h := handle{s: &Server{backends: reg}, nativeRef: catalog.NativeRef{Key: key, Instance: i.ID, Availability: "available"}}
	h.refreshSelectedFile()
	selected, err := os.Stat(path)
	require.NoError(t, err)
	require.That(t, os.SameFile(selected, h.selected) && fileStore(i.Driver) == nil, "missing deletion-only selection")
	require.NoError(t, os.Rename(path, path+".old"))
	require.NoError(t, os.WriteFile(path, []byte("replacement"), 0600))
	h.refreshSelectedFile()
	require.That(t, os.SameFile(selected, h.selected), "rebound to replacement")
}
