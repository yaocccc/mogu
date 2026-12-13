//go:build linux

package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDirectoryTrustConfig(t *testing.T) {
	state, root := t.TempDir(), t.TempDir()
	path := filepath.Join(state, proto.DaemonConfigFile)
	set := func(data string) {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte(data), 0600))
	}
	mkdir := func(name string) trustDirectory {
		t.Helper()
		dir := filepath.Join(root, name)
		require.NoError(t, os.Mkdir(dir, 0700))
		return bindTrustDirectory(dir)
	}
	a, b, child := mkdir("work"), mkdir("work-2"), mkdir("work/child")
	require.That(t, !a.trusted(state), "missing config granted trust")
	set(`{"backends":[],"listen":"127.0.0.1:8765","trustAll":false,"TrustedDirectories":[]}`)
	errs := make(chan error, 3)
	for _, d := range []trustDirectory{a, b, a} {
		go func() { errs <- d.save(state) }()
	}
	for range 3 {
		require.NoError(t, <-errs)
	}
	cfg, err := LoadConfig(state)
	require.NoError(t, err)
	require.That(t, !cfg.TrustAll && cfg.Backends != nil && len(cfg.Backends) == 0 && len(cfg.TrustedDirectories) == 2 && slices.Equal([]string(cfg.Listen), []string{"127.0.0.1:8765"}), cfg)
	require.That(t, a.trusted(state) && b.trusted(state) && !child.trusted(state) && !bindTrustDirectory(root).trusted(state), cfg)
	require.NoError(t, os.Rename(a.path, a.path+".old"))
	mkdir("work")
	require.That(t, !a.current() && !a.trusted(state) && a.save(state) != nil, "replacement inherited live writer")
	link := filepath.Join(root, "alias")
	require.NoError(t, os.Symlink(b.path, link))
	require.That(t, bindTrustDirectory(link).path == "", "symlink offered")
	set(`{"trustAll":true}`)
	require.That(t, child.trusted(state) && b.trusted(state), "global switch ignored")
	set(`{}`)
	require.That(t, !b.trusted(state), "revoked grant reused")
	for _, raw := range []string{
		`{"truſtAll":true,"trustAll":false}`, `{"trustAll":false,"truſtAll":true}`,
		`{"trustAll":true,"TrustAll":false}`, `{"trustAll":true,"unknown":1}`,
		`{"trustAll":"true"}`, `{"trustAll":true,"trustedDirectories":["relative"]}`,
		`{"trustedDirectories":["/a/../b"]}`, `{"trustedDirectories":null}`, `{"trustAll":true}{}`,
	} {
		set(raw)
		require.That(t, !b.trusted(state) && b.save(state) != nil, raw)
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		require.That(t, string(got) == raw, "invalid configuration overwritten")
	}
	set(`{"trustAll":true}`)
	require.NoError(t, os.Chmod(path, 0666))
	require.That(t, !b.trusted(state) && b.save(state) != nil, "unsafe config accepted")
}
