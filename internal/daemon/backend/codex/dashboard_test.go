//go:build unix

package codex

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
	d, err := New(Config{Bin: filepath.Join(root, "absent"), Home: root})
	require.NoError(t, err)
	type wrapper struct{ *Driver }
	w := &wrapper{Driver: d}
	key, src := w.DashboardSource(w)
	require.That(t, key == "" && src == nil, "promoted method granted store access")
	key, src = d.DashboardSource(d)
	require.That(t, key == d.Namespace() && src != nil, "missing store identity")
	_, _, err = (session.ActivityCache{}).Refresh(t.Context(), src, time.Now())
	require.NoError(t, err)
	if _, err := os.Stat(filepath.Join(root, "sessions")); !os.IsNotExist(err) {
		t.Fatal("cold scan created history", err)
	}
	require.NoError(t, os.Rename(root, root+".old"))
	require.NoError(t, os.Mkdir(root, 0700))
	_, _, err = (session.ActivityCache{}).Refresh(t.Context(), src, time.Now())
	require.That(t, err != nil, "accepted a replaced store")
}
