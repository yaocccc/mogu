//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestDashboardSourcesWire(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	now := time.Date(2026, 4, 18, 12, 0, 0, 0, time.Local)
	t.Cleanup(daemon.SetDashboard(nil, func() time.Time { return now }, time.Hour))
	backend := func(id, kind, fake string) daemon.BackendConfig {
		bin, err := filepath.Abs("../../tests/" + fake)
		require.NoError(t, err)
		return daemon.BackendConfig{ID: id, Driver: kind, Enabled: true, Root: filepath.Join(root, id), Bin: bin}
	}
	a, b := backend("a", "pi", "fake_rpc.py"), backend("b", "pi", "fake_rpc.py")
	cx := backend("cx", "codex", "fake_codex_app_server.py")
	write := func(path, records string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
		require.NoError(t, os.WriteFile(path, []byte(strings.ReplaceAll(records, "STAMP", now.Format(time.RFC3339))), 0600))
	}
	// Identical session, entry IDs and timestamps in independent stores.
	for _, p := range []daemon.BackendConfig{a, b} {
		write(filepath.Join(p.Root, "sessions/p/s.jsonl"), `{"type":"session","id":"s","cwd":"/shared"}
{"type":"message","id":"q","timestamp":"STAMP","message":{"role":"user","content":"hello"}}
{"type":"message","id":"r","timestamp":"STAMP","message":{"role":"assistant","model":"pi-model","usage":{"input":2,"output":3,"cacheRead":0,"cacheWrite":0}}}
`)
	}
	rollout := `{"type":"session_meta","payload":{"id":"s","cwd":"/shared"}}
{"type":"turn_context","payload":{"model":"cx-model"}}
{"type":"event_msg","timestamp":"STAMP","payload":{"type":"user_message","message":"hello"}}
{"type":"response_item","timestamp":"STAMP","payload":{"type":"function_call"}}
{"type":"event_msg","timestamp":"STAMP","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":12,"cached_input_tokens":8,"output_tokens":5}}}}
`
	write(filepath.Join(cx.Root, "sessions/2026/04/18/rollout-s.jsonl"), rollout)
	outside := filepath.Join(root, "outside.jsonl")
	write(outside, strings.Replace(rollout, `"id":"s"`, `"id":"outside"`, 1))
	require.NoError(t, os.Symlink(outside, filepath.Join(cx.Root, "sessions/rollout-link.jsonl")))

	// Restart against one state directory. Even first-paint snapshots must
	// belong to the configured set, never to the previous combination.
	scan := func(stores ...daemon.BackendConfig) *view.DashboardStats {
		t.Helper()
		f, stop := recoveryDaemon(t, daemon.Config{Token: "secret", Cwd: root, StateDir: filepath.Join(root, "state"), BackendConfigs: stores, NoPlanUsage: true})
		defer stop()
		w := f.connect(t)
		ready := func(d view.Dashboard) bool {
			if d.Failed || turns(d) >= 0 && turns(d) != len(stores) {
				t.Fatalf("%d stores: failed=%v stale=%v turns=%d", len(stores), d.Failed, d.Stale, turns(d))
			}
			return !d.Loading && !d.Stale
		}
		d := subscribeDashboard(w)
		if !ready(d) {
			d, _ = nextDashboard(w, 0, ready)
		}
		s := d.Window.Stats
		want := view.ActivityTotals{Sessions: len(stores), Projects: 1}
		if d.Window.Counts[d.Window.TodayIndex] != len(stores) || s.TodaySessions != len(stores) || s.TodayProjects != 1 || len(s.ByWeeks) == 0 || s.ByWeeks[0] != want {
			t.Fatalf("%d stores: heatmap=%d stats=%+v", len(stores), d.Window.Counts[d.Window.TodayIndex], s)
		}
		return s
	}
	if s := scan(cx); s.TodayTools != 1 || s.Input != 4 || s.CacheRead != 8 || s.Output != 5 {
		t.Fatalf("Codex only: %+v", s)
	}
	scan(a)
	require.NoError(t, os.Remove(filepath.Join(a.Root, "sessions/p/s.jsonl"))) // retained in the original Pi ledger
	for _, s := range []*view.DashboardStats{scan(a, b, cx), scan(cx, b, a)} {
		if s.TodayTools != 1 || s.Input != 8 || s.Output != 11 || s.CacheRead != 8 || s.CacheHit == nil || *s.CacheHit != 0.5 ||
			!slices.Equal(s.Models, []view.ActivityCount{{Name: "pi-model", Count: 2}, {Name: "cx-model", Count: 1}}) ||
			!slices.Equal(s.Projects, []view.ActivityCount{{Name: "/shared", Count: 3}}) {
			t.Fatalf("combined: %+v", s)
		}
	}
	if s := scan(a); s.Input != 2 || s.Output != 3 || s.TodayTools != 0 {
		t.Fatalf("Pi after removing other stores: %+v", s)
	}
}
