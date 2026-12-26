package pi

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDashboardSourceOwnership(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "store")
	require.NoError(t, os.Mkdir(root, 0700))
	d, err := New(Config{Bin: filepath.Join(root, "absent"), AgentDir: root})
	require.NoError(t, err)
	type wrapper struct{ *Driver }
	w := &wrapper{Driver: d}
	key, src := w.DashboardSource(w)
	require.That(t, key == "" && src == nil, "promoted method granted store access")
	key, src = d.DashboardSource(d)
	require.That(t, key == d.cfg.AgentDir && src != nil, "missing store identity")
	_, _, err = (session.ActivityCache{}).Refresh(t.Context(), src, time.Now())
	require.NoError(t, err)
	dir := filepath.Join(root, "sessions")
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("cold scan created history", err)
	}
	require.NoError(t, os.Mkdir(dir, 0700))
	path := filepath.Join(dir, "history.jsonl")
	require.NoError(t, os.WriteFile(path, nil, 0600))
	err = src.Walk(t.Context(), func(_ string, _ *os.File, _ os.FileInfo) error {
		require.NoError(t, os.Rename(path, path+".old"))
		return os.WriteFile(path, nil, 0600)
	})
	require.That(t, err != nil, "accepted a history file replaced mid-read")
}
