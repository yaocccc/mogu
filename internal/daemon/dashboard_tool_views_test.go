package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDashboardToolUsageReloadDuringScan(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := workerUsageServer(t)
		d := &dashboardFeed{s: s, sources: []session.DashboardSource{dashboardTestSource(t.TempDir(), "store.ledger")}}
		now := time.Now()
		scans := 0
		s.cfg.dashboardScanner = func(_ context.Context, cache session.ActivityCache, _ *session.ActivityWindow, now time.Time) (session.ActivityWindow, error) {
			scans++
			if scans == 1 {
				require.NoError(t, s.plugins.manager.Reload(nil))
			}
			// A scan uses one immutable projection, even after a reload.
			rows := cache.ToolActivity("pi").Read("worker", "call", []byte(`{"kind":"worker-ui","tasks":[{"index":0,"status":"completed","usage":{"turns":3}}]}`))
			w := session.NewActivityWindow(now)
			w.Stats = &session.DashboardStats{}
			for _, row := range rows {
				w.Stats.TodayTurns += row.Turns
			}
			if scans == 1 {
				require.That(t, w.Stats.TodayTurns == 3, "scan lost its projection mid-flight")
			}
			return w, nil
		}
		s.cfg.dashboardInterval = time.Hour
		d.scan(t.Context(), now)
		require.That(t, d.window == nil && d.due(now) == 0, "superseded window published or rescan delayed")
		d.scan(t.Context(), now)
		require.That(t, scans == 2 && d.fresh && d.window.Stats.TodayTurns == 0 && d.due(now) > 0)
	})
}

// The second store can decode the same fixture but opts into a different
// tool namespace. Its unchanged receipts must survive the first's reload.
type otherToolStore struct{ session.ActivitySource }

func (otherToolStore) ToolActivityKind() string { return "codex" }

func TestDashboardToolViewReload(t *testing.T) {
	t.Parallel()
	state, root := t.TempDir(), t.TempDir()
	dir := filepath.Join(root, "sessions", "project")
	require.NoError(t, os.MkdirAll(dir, 0700))
	now := time.Now()
	body := fmt.Sprintf(`{"type":"session","id":"parent","cwd":"/project"}
{"type":"message","id":"a","timestamp":%q,"message":{"role":"toolResult","toolName":"run","toolCallId":"a","details":{"jobs":[{"id":1,"done":true,"stats":{"turns":3}}]}}}
`, now.Format(time.RFC3339))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "parent.jsonl"), []byte(body), 0600))
	require.NoError(t, os.Mkdir(filepath.Join(state, "plugins"), 0700))
	write := func(title, field string) {
		t.Helper()
		code := fmt.Sprintf(`return {id="run", description="Test", onLoad=function(m)
			m.tools.register{driver={"pi"},tool="run",card={title=%q}}
			m.tools.usage{driver={"pi"},tool="run",each="details.jobs",index=".id",final={when={path=".done",eq=true},usage=%q}}
		end}`, title, field)
		require.NoError(t, os.WriteFile(filepath.Join(state, "plugins", "run.lua"), []byte(code), 0600))
	}

	// Exercise the actual manager -> cardsChanged -> dashboard wake path.
	start := func() *dashboardFeed {
		ctx, cancel := context.WithCancel(t.Context())
		s := &Server{ctx: ctx, cfg: Config{StateDir: state}}
		s.initPlugins()
		s.dashboard = &dashboardFeed{s: s, wake: make(chan struct{}, 1), path: filepath.Join(state, "activity.json"),
			sources: []session.DashboardSource{
				dashboardTestSource(root, "store.ledger"),
				{Reader: otherToolStore{dashboardTestSource(root, "").Reader}, Ledger: "other.ledger"},
			}}
		s.wg.Go(s.watchPluginCards)
		t.Cleanup(func() {
			cancel()
			s.wg.Wait()
			s.plugins.manager.Close()
		})
		require.NoError(t, s.plugins.manager.Reload([]string{"run"}))
		return s.dashboard
	}
	scan := func(d *dashboardFeed, turns int) string {
		t.Helper()
		select {
		case <-d.wake:
		case <-time.After(3 * time.Second):
			t.Fatal("tool-only change did not wake dashboard")
		}
		require.That(t, d.due(now) == 0, "usage change did not bypass scan interval")
		d.scan(d.s.ctx, now)
		require.That(t, d.fresh && d.window.Stats.TodayTurns == turns, d.window)
		data, err := os.ReadFile(filepath.Join(state, "store.ledger", "sources-v5.json"))
		require.NoError(t, err)
		return string(data)
	}
	write("Run", ".missing")
	d := start()
	before := scan(d, 0)
	otherReceipts := func() string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(state, "other.ledger", "sources-v5.json"))
		require.NoError(t, err)
		return string(raw)
	}
	stable := otherReceipts()
	write("Run", ".stats")
	require.NoError(t, d.s.plugins.manager.ReloadOne("run"))
	after := scan(d, 3)
	require.That(t, after != before, "usage change did not update receipts")
	require.That(t, stable == otherReceipts(), "unrelated store receipts changed")
	write("Updated", ".stats")
	require.NoError(t, d.s.plugins.manager.ReloadOne("run"))
	require.That(t, d.due(now) > 0, "presentation-only reload scheduled a scan")

	restarted := start()
	require.That(t, scan(restarted, 3) == after, "same rules on restart invalidated receipts")
	require.NoError(t, restarted.s.plugins.manager.Reload(nil))
	require.That(t, scan(restarted, 3) != after, "removing the last usage rule did not invalidate receipts")
}
