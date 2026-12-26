//go:build linux

package daemon_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// fakeScan counts scans; each successful scan reports its own number as
// today's turns, so every scan changes the published data.
type fakeScan struct {
	mu      sync.Mutex
	calls   int
	fail    bool
	gate    chan struct{} // nil or closed = open
	started chan int
}

func newFakeScan() *fakeScan { return &fakeScan{started: make(chan int, 64)} }

func (f *fakeScan) scan(ctx context.Context, _ session.ActivityCache, _ *session.ActivityWindow, now time.Time) (session.ActivityWindow, error) {
	f.mu.Lock()
	f.calls++
	n, fail, gate := f.calls, f.fail, f.gate
	f.mu.Unlock()
	select {
	case f.started <- n:
	default:
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return session.ActivityWindow{}, ctx.Err()
		}
	}
	if fail {
		return session.ActivityWindow{}, errors.New("scan failed")
	}
	w := session.NewActivityWindow(now)
	w.Counts[w.TodayIndex] = n
	w.Stats = &session.DashboardStats{TodayTurns: n}
	w.AsOf = now
	return w, nil
}

func (f *fakeScan) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeScan) waitStart(t *testing.T) int {
	t.Helper()
	select {
	case n := <-f.started:
		return n
	case <-time.After(5 * time.Second):
		t.Fatal("no scan started")
		return 0
	}
}

func subscribeDashboard(w *wire) view.Dashboard {
	w.t.Helper()
	return callResult[view.Dashboard](w, proto.MethodDashboardSubscribe, nil)
}

func dashboardEvents(w *wire) []view.Dashboard {
	w.t.Helper()
	return decodedWireEvents[view.Dashboard](w.t, w.events, proto.EventDashboardChanged)
}

// nextDashboard reads until a dashboard.changed after the first skip events
// satisfies ok.
func nextDashboard(w *wire, skip int, ok func(view.Dashboard) bool) (view.Dashboard, int) {
	w.t.Helper()
	for {
		ds := dashboardEvents(w)
		for i := skip; i < len(ds); i++ {
			if ok(ds[i]) {
				return ds[i], i + 1
			}
		}
		w.read()
	}
}

func turns(d view.Dashboard) int {
	if d.Window == nil || d.Window.Stats == nil {
		return -1
	}
	return d.Window.Stats.TodayTurns
}

// Wire RPC smoke: dashboard.subscribe shares one in-flight scan across clients,
// ignores non-subscribers, and dashboard.unsubscribe is idempotent.
func TestDashboardSubscribeWire(t *testing.T) {
	t.Parallel()
	fs := newFakeScan()
	gate := make(chan struct{})
	fs.gate = gate
	bin := fixtureScript(t, fakeRPCScript)
	f := newWireDaemon(t, func(c *daemon.Config) {
		c.Backends = nil
		c.BackendConfigs = daemon.FixturePiBackend(filepath.Join(c.Cwd, "agent"), bin)
		daemon.SetConfigDashboard(c, fs.scan, nil, time.Hour)
	})
	a, b, c := f.connect(t), f.connect(t), f.connect(t)
	first := subscribeDashboard(a)
	require.Thatf(t, first.Loading && first.Window == nil && first.Revision != 0, "first snapshot: %+v", first)
	fs.waitStart(t)
	second := subscribeDashboard(b)
	require.Thatf(t, second.Revision == first.Revision && second.Loading, "second subscriber: %+v", second)
	close(gate)
	da, _ := nextDashboard(a, 0, func(d view.Dashboard) bool { return turns(d) == 1 })
	db, _ := nextDashboard(b, 0, func(d view.Dashboard) bool { return turns(d) == 1 })
	require.Thatf(t, da.Revision == db.Revision && !da.Loading && !da.Stale && !da.Failed, "shared snapshot: %+v / %+v", da, db)
	c.call(proto.MethodDaemonInfo, nil, nil)
	require.That(t, len(dashboardEvents(c)) == 0 && fs.count() == 1, fs.count())
	a.call(proto.MethodDashboardUnsubscribe, nil, nil)
	a.call(proto.MethodDashboardUnsubscribe, nil, nil)
}

// The real scanner reads history (including Worker task reports), keeps
// only aggregates in Mogu's state directory, and a restarted daemon paints
// from that cache before any scan finishes.
func TestDashboardRealScanAndCache(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	agent := filepath.Join(root, "agent")
	state := filepath.Join(root, "state")
	require.NoError(t, os.Mkdir(state, 0700))
	bin := fixtureScript(t, fakeRPCScript)
	cfg := daemon.Config{
		Token: "secret", Cwd: root, StateDir: state, NoPlanUsage: true,
		BackendConfigs: daemon.FixturePiBackend(agent, bin),
	}
	daemon.SetConfigDashboard(&cfg, nil, nil, time.Hour)
	daemon.EnableWorkerUsageExample(t, &cfg)
	f := fixture{root: root, agent: agent}.serve(t, cfg)

	now := time.Now()
	dir := filepath.Join(f.agent, "sessions", "p")
	require.NoError(t, os.MkdirAll(dir, 0700))
	record := func(id, msg string) string {
		return fmt.Sprintf(`{"type":"message","id":%q,"timestamp":%q,"message":%s}`, id, now.Format(time.RFC3339), msg)
	}
	task := fmt.Sprintf(`{"role":"toolResult","toolName":"worker","toolCallId":"call","details":{"kind":"worker-ui","batchId":"b","tasks":[{"index":0,"finishedAt":%d,"status":"completed","result":{"execution":{"actual_model_id":"provider/child","usage":{"turns":4,"input":7,"output":1,"cacheRead":0,"cacheWrite":0}}}}]}}`, now.UnixMilli())
	lines := []string{`{"type":"session","id":"s","cwd":"/project"}`,
		fmt.Sprintf(`{"type":"message","id":"old","timestamp":%q,"message":{"role":"user","content":"old"}}`, now.AddDate(0, 0, -30*7).Format(time.RFC3339)),
		record("q", `{"role":"user","content":"SECRET-PROMPT-TEXT"}`),
		record("a", `{"role":"assistant","model":"parent-model","content":[{"type":"text","text":"SECRET-ANSWER"}],"usage":{"input":2,"output":3,"cacheRead":0,"cacheWrite":0}}`),
		record("r", task)}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "s.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0600))
	a := f.connect(t)
	subscribeDashboard(a)
	got, _ := nextDashboard(a, 0, func(d view.Dashboard) bool { return turns(d) >= 0 && !d.Loading })
	s := got.Window.Stats
	w := got.Window
	require.Thatf(t, len(w.Counts) == 36*7 && w.Counts[w.TodayIndex-30*7] == 1 && len(s.ByWeeks) == 36, "extended heatmap: %+v", w)
	require.Thatf(t, !(got.Failed) && s.TodayTurns == 5 && got.Window.Counts[got.Window.TodayIndex] == 5 && s.Input == 9 && s.TodaySessions == 1 && slices.ContainsFunc(s.Models, func(c view.ActivityCount) bool { return c.Name == "child" }), "real scan: %+v %+v", got, s)
	for _, e := range a.events {
		require.That(t, !strings.Contains(string(e.Data), "SECRET"), "dashboard event carries transcript text")
	}
	abs, _ := filepath.Abs(f.agent)
	cache := filepath.Join(f.root, "state", "dashboard", fmt.Sprintf("%x.json", sha256.Sum256([]byte(abs))))
	info, err := os.Stat(cache)
	require.Thatf(t, err == nil && info.Mode().Perm() == 0600, "snapshot %s: %v %v", cache, info, err)
	st, err := os.Stat(cache + ".ledger")
	require.Thatf(t, err == nil && st.IsDir() && st.Mode().Perm() == 0700, "ledger: %v %v", st, err)
	st, err = os.Stat(filepath.Dir(cache))
	require.Thatf(t, err == nil && st.Mode().Perm() == 0700, "cache dir: %v %v", st, err)
	err = filepath.WalkDir(filepath.Dir(cache), func(path string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(raw), "SECRET") {
			return fmt.Errorf("%s stores transcript text", path)
		}
		return err
	})
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(f.root, ".pi", "cache"))
	require.That(t, errors.Is(err, os.ErrNotExist), "wrote outside Mogu's state directory")
	f.s.Close()

	// Restart with a scan that never finishes: data can only come from disk.
	fs := newFakeScan()
	fs.gate = make(chan struct{})
	cfg2 := daemon.Config{
		Token: "secret", Cwd: root, StateDir: state, NoPlanUsage: true,
		BackendConfigs: daemon.FixturePiBackend(agent, bin),
	}
	daemon.SetConfigDashboard(&cfg2, fs.scan, nil, time.Hour)
	g := fixture{root: root, agent: agent}.serve(t, cfg2)
	b := g.connect(t)
	cached := subscribeDashboard(b)
	if cached.Window == nil {
		cached, _ = nextDashboard(b, 0, func(d view.Dashboard) bool { return d.Window != nil })
	}
	require.Thatf(t, cached.Stale && turns(cached) == 5 && cached.Window.Counts == got.Window.Counts && cached.Window.Start == got.Window.Start, "cached snapshot %+v, scanned %+v", cached, got)
}
