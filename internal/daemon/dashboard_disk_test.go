package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDashboardHeatmapCacheRequiresScanTime(t *testing.T) {
	t.Parallel()
	now := time.Now()
	path := filepath.Join(t.TempDir(), "activity.json")
	w := session.NewActivityWindow(now)
	w.Counts[w.TodayIndex] = 9
	raw, err := json.Marshal(map[string]any{"day": now.Format(time.DateOnly), "counts": w.Counts})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0600))
	require.That(t, loadActivityWindow(path, now) == nil, "accepted a heatmap without a scan time")

	// A current cache can omit oversized statistics but still serve the heatmap.
	w.AsOf = now
	require.NoError(t, saveActivityWindow(path, w))
	got := loadActivityWindow(path, now)
	require.That(t, got != nil && got.AsOf.Equal(now) && got.Counts == w.Counts && got.Stats == nil, "lost current heatmap-only cache")
}

func TestDashboardSnapshotsNeverSeedLedgers(t *testing.T) {
	t.Parallel()
	now := time.Now()
	for _, name := range []string{"single", "multiple"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			d := dashboardFeed{path: filepath.Join(dir, "a.json"), sources: []session.DashboardSource{dashboardTestSource(t.TempDir(), "a.json.ledger")}}
			w := session.NewActivityWindow(now)
			w.AsOf = now
			w.Counts[w.TodayIndex] = 9
			require.NoError(t, saveActivityWindow(d.path, w))
			if name == "multiple" {
				d.sources = append(d.sources, dashboardTestSource(t.TempDir(), "b.json.ledger"))
				d.path = filepath.Join(dir, "combined.json")
			}
			got, err := d.refresh(t.Context(), session.ActivityCache{}, &w, now)
			require.NoError(t, err)
			require.Thatf(t, got.Counts[got.TodayIndex] == 0, "snapshot became activity for %d stores", len(d.sources))
			_, err = os.Stat(filepath.Join(dir, "a.json.ledger", "seeded"))
			require.That(t, os.IsNotExist(err), "created migration marker")
		})
	}
}
