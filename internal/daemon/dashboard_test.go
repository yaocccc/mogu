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
	"sync/atomic"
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

func (f *fakeScan) scan(ctx context.Context, cache session.ActivityCache, _ *session.ActivityWindow, now time.Time) (session.ActivityWindow, session.ActivityCache, error) {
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
			return session.ActivityWindow{}, cache, ctx.Err()
		}
	}
	if fail {
		return session.ActivityWindow{}, cache, errors.New("scan failed")
	}
	w := session.NewActivityWindow(now)
	w.Counts[w.TodayIndex] = n
	w.Stats = &session.DashboardStats{TodayTurns: n}
	w.AsOf = now
	return w, cache, nil
}

func (f *fakeScan) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeScan) set(fn func(f *fakeScan)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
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

func setupDashboard(t *testing.T, scan daemon.DashboardScanner, clock func() time.Time, interval time.Duration) fixture {
	t.Helper()
	t.Cleanup(daemon.SetDashboard(scan, clock, interval)) // runs after the server is closed
	return setupWith(t, "", func(c *daemon.Config) { c.StateDir = filepath.Join(c.Cwd, "state") })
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

func increasing(t *testing.T, after uint64, ds []view.Dashboard) {
	t.Helper()
	for _, d := range ds {
		require.Thatf(t, d.Revision > after, "revision %d after %d", d.Revision, after)
		after = d.Revision
	}
}

func turns(d view.Dashboard) int {
	if d.Window == nil || d.Window.Stats == nil {
		return -1
	}
	return d.Window.Stats.TodayTurns
}

// Two subscribers share one scan; a connection that never subscribed gets
// nothing and causes no scan.
func TestDashboardSharedScan(t *testing.T) {
	fs := newFakeScan()
	gate := make(chan struct{})
	fs.gate = gate
	f := setupDashboard(t, fs.scan, nil, time.Hour)
	a, b, c := f.connect(t), f.connect(t), f.connect(t)
	c.call(proto.MethodDaemonInfo, nil, nil)
	time.Sleep(100 * time.Millisecond)
	n := fs.count()
	require.Thatf(t, n == 0, "%d scans without a subscriber", n)
	first := subscribeDashboard(a)
	require.Thatf(t, first.Loading && first.Window == nil && first.Revision != 0, "first snapshot: %+v", first)
	fs.waitStart(t)
	// Joining during the scan, and subscribing again, change nothing.
	second := subscribeDashboard(b)
	require.Thatf(t, second.Revision == first.Revision && second.Loading, "second subscriber: %+v", second)
	repeat := subscribeDashboard(a)
	require.Thatf(t, repeat.Revision == first.Revision, "repeated subscribe: %+v", repeat)
	close(gate)
	da, _ := nextDashboard(a, 0, func(d view.Dashboard) bool { return turns(d) == 1 })
	db, _ := nextDashboard(b, 0, func(d view.Dashboard) bool { return turns(d) == 1 })
	require.Thatf(t, da.Revision == db.Revision && !da.Loading && !da.Stale && !da.Failed && da.Window.Counts[da.Window.TodayIndex] == 1, "shared snapshot: %+v / %+v", da, db)
	require.Thatf(t, da.Window.Start == time.Now().AddDate(0, 0, -da.Window.TodayIndex).Format(time.DateOnly), "window start %s, today index %d", da.Window.Start, da.Window.TodayIndex)
	increasing(t, first.Revision, dashboardEvents(a))
	increasing(t, first.Revision, dashboardEvents(b))
	c.call(proto.MethodDaemonInfo, nil, nil)
	require.That(t, len(dashboardEvents(c)) == 0, "a connection that never subscribed received dashboard.changed")
	n = fs.count()
	require.Thatf(t, n == 1, "%d scans for two subscribers", n)
	// A later subscriber gets the shared result at once, without a scan.
	d := f.connect(t)
	got := subscribeDashboard(d)
	require.Thatf(t, got.Revision == da.Revision && turns(got) == 1, "late subscriber: %+v", got)
	time.Sleep(50 * time.Millisecond)
	n = fs.count()
	require.Thatf(t, n == 1, "%d scans within the interval", n)
}

// Leaving stops events for that connection only; with no subscriber left
// the daemon stops scanning, and a reconnecting client gets the cache.
func TestDashboardUnsubscribeDisconnectReconnect(t *testing.T) {
	fs := newFakeScan()
	const interval = 30 * time.Millisecond
	f := setupDashboard(t, fs.scan, nil, interval)
	a, b := f.connect(t), f.connect(t)
	subscribeDashboard(a)
	subscribeDashboard(b)
	nextDashboard(a, 0, func(d view.Dashboard) bool { return turns(d) >= 1 })
	nextDashboard(b, 0, func(d view.Dashboard) bool { return turns(d) >= 1 })
	a.call(proto.MethodDashboardUnsubscribe, nil, nil)
	a.call(proto.MethodDashboardUnsubscribe, nil, nil) // idempotent
	seen := len(dashboardEvents(a))
	_, i := nextDashboard(b, len(dashboardEvents(b)), func(view.Dashboard) bool { return true })
	last, _ := nextDashboard(b, i, func(view.Dashboard) bool { return true })
	a.call(proto.MethodDaemonInfo, nil, nil)
	require.That(t, len(dashboardEvents(a)) == seen, "events after dashboard.unsubscribe")
	increasing(t, 0, dashboardEvents(b))
	// The last subscriber disconnects: at most the scan in flight finishes.
	b.c.CloseNow()
	time.Sleep(3 * interval)
	before := fs.count()
	time.Sleep(10 * interval)
	n := fs.count()
	require.Thatf(t, n <= before, "%d scans after the last subscriber left", n-before)
	// Reconnecting: the shared snapshot answers at once.
	r := f.connect(t)
	got := subscribeDashboard(r)
	require.Thatf(t, !got.Loading && turns(got) >= turns(last) && got.Revision >= last.Revision, "reconnect snapshot %+v, last %+v", got, last)
	nextDashboard(r, 0, func(d view.Dashboard) bool { return turns(d) > turns(got) })
}

// A failure keeps the last window; a new day hides yesterday's statistics
// until the next scan; shutdown cancels a scan in flight.
func TestDashboardFailureNewDayShutdown(t *testing.T) {
	fs := newFakeScan()
	fs.fail = true
	var offset atomic.Int64
	clock := func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }
	const interval = 30 * time.Millisecond
	f := setupDashboard(t, fs.scan, clock, interval)
	a := f.connect(t)
	subscribeDashboard(a)
	failed, i := nextDashboard(a, 0, func(d view.Dashboard) bool { return d.Failed })
	require.Thatf(t, !failed.Loading && failed.Window == nil, "failure without data: %+v", failed)
	fs.set(func(f *fakeScan) { f.fail = false })
	good, i := nextDashboard(a, i, func(d view.Dashboard) bool { return turns(d) > 0 })
	require.Thatf(t, !good.Failed && !good.Loading && !good.Stale, "after recovery: %+v", good)
	fs.set(func(f *fakeScan) { f.fail = true })
	kept, i := nextDashboard(a, i, func(d view.Dashboard) bool { return d.Failed })
	require.Thatf(t, turns(kept) == turns(good) && !kept.Loading, "failure dropped the last window: %+v", kept)
	fs.set(func(f *fakeScan) { f.fail = false })
	good, i = nextDashboard(a, i, func(d view.Dashboard) bool { return !d.Failed && turns(d) > 0 })
	// A new day: before the next scan finishes, the old statistics are hidden.
	gate := make(chan struct{})
	fs.set(func(f *fakeScan) { f.gate = gate })
	for len(fs.started) > 0 {
		<-fs.started
	}
	offset.Store(int64(24 * time.Hour))
	stale, i := nextDashboard(a, i, func(d view.Dashboard) bool { return d.Window != nil && d.Window.Stats == nil })
	require.Thatf(t, stale.Stale && stale.Loading && stale.Window.Start == good.Window.Start && stale.Window.TodayIndex == good.Window.TodayIndex, "new day snapshot: %+v", stale)
	fs.waitStart(t)
	close(gate)
	today, i := nextDashboard(a, i, func(d view.Dashboard) bool { return turns(d) > 0 })
	want := clock().Format(time.DateOnly)
	start, _ := time.ParseInLocation(time.DateOnly, today.Window.Start, time.Local)
	require.Thatf(t, !today.Stale && start.AddDate(0, 0, today.Window.TodayIndex).Format(time.DateOnly) == want, "new day %+v, want today %s", today, want)
	// Shutdown cancels a blocked scan and waits for the loop.
	fs.set(func(f *fakeScan) { f.gate = make(chan struct{}) })
	for len(fs.started) > 0 {
		<-fs.started
	}
	fs.waitStart(t)
	done := make(chan error, 1)
	go func() { done <- f.s.Close() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close waited for a blocked scan")
	}
	_ = i
}

// The real scanner reads history (including Worker task reports), keeps
// only aggregates in Mogu's state directory, and a restarted daemon paints
// from that cache before any scan finishes.
func TestDashboardRealScanAndCache(t *testing.T) {
	t.Cleanup(daemon.SetDashboard(nil, nil, time.Hour))
	f := setupWith(t, "", func(c *daemon.Config) {
		c.StateDir = filepath.Join(c.Cwd, "state")
		daemon.EnableWorkerUsageExample(t, c)
	})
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
	t.Cleanup(daemon.SetDashboard(fs.scan, nil, time.Hour)) // after the server below is closed
	g := restartAt(t, f.root, f.agent)
	b := g.connect(t)
	cached := subscribeDashboard(b)
	if cached.Window == nil {
		cached, _ = nextDashboard(b, 0, func(d view.Dashboard) bool { return d.Window != nil })
	}
	require.Thatf(t, cached.Stale && turns(cached) == 5 && cached.Window.Counts == got.Window.Counts && cached.Window.Start == got.Window.Start, "cached snapshot %+v, scanned %+v", cached, got)
}

// restartAt starts another server on an existing agent and state directory.
func restartAt(t *testing.T, root, agent string) fixture {
	t.Helper()
	return setupWith(t, "", func(c *daemon.Config) {
		c.Cwd, c.BackendConfigs[0].Root, c.StateDir = root, agent, filepath.Join(root, "state")
	})
}

// Rescans that find the same history publish nothing (no loading flash, no
// repeated full snapshot), and scans stay at most one per interval.
func TestDashboardRescanWithoutChangeIsSilent(t *testing.T) {
	var calls atomic.Int32
	scan := func(_ context.Context, cache session.ActivityCache, _ *session.ActivityWindow, now time.Time) (session.ActivityWindow, session.ActivityCache, error) {
		calls.Add(1)
		w := session.NewActivityWindow(now)
		w.Counts[w.TodayIndex] = 3
		w.Stats = &session.DashboardStats{TodayTurns: 3}
		w.AsOf = now
		return w, cache, nil
	}
	const interval = 25 * time.Millisecond
	f := setupDashboard(t, scan, nil, interval)
	a := f.connect(t)
	start := time.Now()
	subscribeDashboard(a)
	nextDashboard(a, 0, func(d view.Dashboard) bool { return turns(d) == 3 })
	time.Sleep(12 * interval)
	a.call(proto.MethodDaemonInfo, nil, nil)
	elapsed := time.Since(start)
	events := len(dashboardEvents(a))
	require.Thatf(t, events == 1, "%d dashboard.changed for unchanged history", events)
	n := int(calls.Load())
	require.Thatf(t, n >= 3 && n <= int(elapsed/interval)+2, "%d scans in %v at a %v interval", n, elapsed, interval)
}
