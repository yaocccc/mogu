package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

type schedulerScan struct {
	mu      sync.Mutex
	calls   int
	fail    bool
	gate    chan struct{}
	started chan int
}

func newSchedulerScan() *schedulerScan {
	return &schedulerScan{started: make(chan int, 64)}
}

func (f *schedulerScan) scan(ctx context.Context, _ session.ActivityCache, _ *session.ActivityWindow, now time.Time) (session.ActivityWindow, error) {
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

func (f *schedulerScan) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *schedulerScan) set(fn func(*schedulerScan)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func startDashboardFeed(t *testing.T, scan DashboardScanner, clock func() time.Time, interval time.Duration) (*Server, *dashboardFeed, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	m := plugin.New("", nil)
	s := &Server{
		ctx: ctx,
		cfg: Config{
			dashboardScanner:  scan,
			dashboardClock:    clock,
			dashboardInterval: interval,
		},
		plugins: pluginBridge{manager: m},
	}
	d := &dashboardFeed{
		s:       s,
		wake:    make(chan struct{}, 1),
		subs:    map[*peer]bool{},
		sources: []session.DashboardSource{{Ledger: "fake.ledger"}},
	}
	s.wg.Go(d.run)
	t.Cleanup(func() {
		cancel()
		s.wg.Wait()
		m.Close()
	})
	return s, d, cancel
}

func dashSubscribe(t *testing.T, d *dashboardFeed, p *peer, id uint64) view.Dashboard {
	t.Helper()
	d.subscribe(p, id, true)
	for {
		msg := <-p.out
		var f proto.Frame
		require.NoError(t, json.Unmarshal(msg.data, &f))
		if f.ID == id {
			require.That(t, f.Error == nil, f.Error)
			var out view.Dashboard
			require.NoError(t, json.Unmarshal(f.Result, &out))
			return out
		}
	}
}

func drainDashboardEvents(t *testing.T, p *peer) []view.Dashboard {
	t.Helper()
	var out []view.Dashboard
	for len(p.out) > 0 {
		msg := <-p.out
		var f proto.Frame
		require.NoError(t, json.Unmarshal(msg.data, &f))
		if f.Event == proto.EventDashboardChanged {
			var v view.Dashboard
			require.NoError(t, json.Unmarshal(f.Data, &v))
			out = append(out, v)
		}
	}
	return out
}

func dashTurns(d view.Dashboard) int {
	if d.Window == nil || d.Window.Stats == nil {
		return -1
	}
	return d.Window.Stats.TodayTurns
}

func dashIncreasing(t *testing.T, after uint64, ds []view.Dashboard) {
	t.Helper()
	for _, d := range ds {
		require.Thatf(t, d.Revision > after, "revision %d after %d", d.Revision, after)
		after = d.Revision
	}
}

func TestDashboardSharedScan(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		fs := newSchedulerScan()
		gate := make(chan struct{})
		fs.gate = gate
		s, d, _ := startDashboardFeed(t, fs.scan, nil, time.Hour)
		a := &peer{ctx: s.ctx, out: make(chan outgoing, 32)}
		b := &peer{ctx: s.ctx, out: make(chan outgoing, 32)}
		c := &peer{ctx: s.ctx, out: make(chan outgoing, 32)}

		time.Sleep(10 * time.Minute)
		synctest.Wait()
		require.That(t, fs.count() == 0, "scanned without a subscriber")

		first := dashSubscribe(t, d, a, 1)
		require.Thatf(t, first.Loading && first.Window == nil && first.Revision != 0, "first snapshot: %+v", first)
		<-fs.started
		synctest.Wait()

		// Joining during the scan, and subscribing again, change nothing.
		second := dashSubscribe(t, d, b, 2)
		require.Thatf(t, second.Revision == first.Revision && second.Loading, "second subscriber: %+v", second)
		repeat := dashSubscribe(t, d, a, 3)
		require.Thatf(t, repeat.Revision == first.Revision, "repeated subscribe: %+v", repeat)

		close(gate)
		synctest.Wait()
		ea, eb := drainDashboardEvents(t, a), drainDashboardEvents(t, b)
		require.That(t, len(ea) == 1 && len(eb) == 1, ea, eb)
		da, db := ea[0], eb[0]
		require.Thatf(t, da.Revision == db.Revision && dashTurns(da) == 1 && !da.Loading && !da.Stale && !da.Failed && da.Window.Counts[da.Window.TodayIndex] == 1, "shared snapshot: %+v / %+v", da, db)
		require.Thatf(t, da.Window.Start == time.Now().AddDate(0, 0, -da.Window.TodayIndex).Format(time.DateOnly), "window start %s, today index %d", da.Window.Start, da.Window.TodayIndex)
		dashIncreasing(t, first.Revision, ea)
		dashIncreasing(t, first.Revision, eb)
		require.That(t, len(drainDashboardEvents(t, c)) == 0, "non-subscriber received dashboard.changed")
		require.That(t, fs.count() == 1, fs.count())

		// A later subscriber gets the shared result at once, without a scan.
		late := &peer{ctx: s.ctx, out: make(chan outgoing, 8)}
		got := dashSubscribe(t, d, late, 4)
		require.Thatf(t, got.Revision == da.Revision && dashTurns(got) == 1, "late subscriber: %+v", got)
		time.Sleep(30 * time.Minute)
		synctest.Wait()
		require.That(t, fs.count() == 1, "extra scan within interval")
	})
}

func TestDashboardUnsubscribeDisconnectReconnect(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		fs := newSchedulerScan()
		const interval = time.Minute
		s, d, _ := startDashboardFeed(t, fs.scan, nil, interval)
		a := &peer{ctx: s.ctx, out: make(chan outgoing, 32)}
		b := &peer{ctx: s.ctx, out: make(chan outgoing, 32)}

		dashSubscribe(t, d, a, 1)
		dashSubscribe(t, d, b, 2)
		synctest.Wait()
		require.That(t, len(drainDashboardEvents(t, a)) == 1 && len(drainDashboardEvents(t, b)) == 1)

		d.unsubscribe(a, 3)
		d.unsubscribe(a, 4) // idempotent
		drainDashboardEvents(t, a)

		time.Sleep(2 * interval)
		synctest.Wait()
		require.That(t, len(drainDashboardEvents(t, a)) == 0, "events after dashboard.unsubscribe")
		eb := drainDashboardEvents(t, b)
		require.That(t, len(eb) == 2, eb)
		dashIncreasing(t, 0, eb)
		last := eb[len(eb)-1]

		// The last subscriber leaves: scanning stops completely.
		d.leave(b)
		before := fs.count()
		time.Sleep(10 * interval)
		synctest.Wait()
		require.Thatf(t, fs.count() == before, "%d scans after last subscriber left", fs.count()-before)

		// Reconnecting answers immediately from the cached snapshot, then resumes scanning.
		r := &peer{ctx: s.ctx, out: make(chan outgoing, 32)}
		got := dashSubscribe(t, d, r, 5)
		require.Thatf(t, !got.Loading && dashTurns(got) >= dashTurns(last) && got.Revision >= last.Revision, "reconnect snapshot %+v, last %+v", got, last)
		synctest.Wait()
		er := drainDashboardEvents(t, r)
		require.That(t, len(er) >= 1 && dashTurns(er[len(er)-1]) > dashTurns(got), er)
	})
}

func TestDashboardFailureNewDayShutdown(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		fs := newSchedulerScan()
		fs.fail = true
		var offset atomic.Int64
		clock := func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }
		const interval = time.Minute
		s, d, cancel := startDashboardFeed(t, fs.scan, clock, interval)
		a := &peer{ctx: s.ctx, out: make(chan outgoing, 32)}

		dashSubscribe(t, d, a, 1)
		synctest.Wait()
		ev := drainDashboardEvents(t, a)
		require.That(t, len(ev) == 1 && ev[0].Failed && !ev[0].Loading && ev[0].Window == nil, ev)

		fs.set(func(f *schedulerScan) { f.fail = false })
		time.Sleep(interval)
		synctest.Wait()
		ev = drainDashboardEvents(t, a)
		require.That(t, len(ev) == 1 && !ev[0].Failed && !ev[0].Loading && !ev[0].Stale && dashTurns(ev[0]) > 0, ev)
		good := ev[0]

		fs.set(func(f *schedulerScan) { f.fail = true })
		time.Sleep(interval)
		synctest.Wait()
		ev = drainDashboardEvents(t, a)
		require.That(t, len(ev) == 1 && ev[0].Failed && !ev[0].Loading && dashTurns(ev[0]) == dashTurns(good), ev)

		fs.set(func(f *schedulerScan) { f.fail = false })
		time.Sleep(interval)
		synctest.Wait()
		ev = drainDashboardEvents(t, a)
		require.That(t, len(ev) == 1 && !ev[0].Failed && dashTurns(ev[0]) > 0, ev)
		good = ev[0]

		// A new day hides yesterday's statistics until the next scan finishes.
		gate := make(chan struct{})
		fs.set(func(f *schedulerScan) { f.gate = gate })
		for len(fs.started) > 0 {
			<-fs.started
		}
		offset.Store(int64(24 * time.Hour))
		time.Sleep(interval)
		<-fs.started
		synctest.Wait()
		ev = drainDashboardEvents(t, a)
		require.That(t, len(ev) == 1 && ev[0].Stale && ev[0].Loading && ev[0].Window != nil && ev[0].Window.Stats == nil &&
			ev[0].Window.Start == good.Window.Start && ev[0].Window.TodayIndex == good.Window.TodayIndex, ev)

		close(gate)
		synctest.Wait()
		ev = drainDashboardEvents(t, a)
		require.That(t, len(ev) == 1 && !ev[0].Stale && dashTurns(ev[0]) > 0, ev)
		today := ev[0]
		want := clock().Format(time.DateOnly)
		start, _ := time.ParseInLocation(time.DateOnly, today.Window.Start, time.Local)
		require.Thatf(t, start.AddDate(0, 0, today.Window.TodayIndex).Format(time.DateOnly) == want, "new day %+v, want %s", today, want)

		// Shutdown cancels a blocked scan and waits for the loop to exit.
		fs.set(func(f *schedulerScan) { f.gate = make(chan struct{}) })
		for len(fs.started) > 0 {
			<-fs.started
		}
		time.Sleep(interval)
		<-fs.started
		synctest.Wait()
		cancel()
		s.wg.Wait()
	})
}

func TestDashboardRescanWithoutChangeIsSilent(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		scan := func(_ context.Context, _ session.ActivityCache, _ *session.ActivityWindow, now time.Time) (session.ActivityWindow, error) {
			calls.Add(1)
			w := session.NewActivityWindow(now)
			w.Counts[w.TodayIndex] = 3
			w.Stats = &session.DashboardStats{TodayTurns: 3}
			w.AsOf = now
			return w, nil
		}
		const interval = time.Minute
		s, d, _ := startDashboardFeed(t, scan, nil, interval)
		a := &peer{ctx: s.ctx, out: make(chan outgoing, 32)}
		dashSubscribe(t, d, a, 1)
		synctest.Wait()
		ev := drainDashboardEvents(t, a)
		require.That(t, len(ev) == 1 && dashTurns(ev[0]) == 3, ev)

		time.Sleep(12 * interval)
		synctest.Wait()
		require.That(t, len(drainDashboardEvents(t, a)) == 0, "dashboard.changed emitted for unchanged history")
		n := int(calls.Load())
		require.Thatf(t, n == 13, "expected 13 scans (initial + 12 intervals), got %d", n)
	})
}
