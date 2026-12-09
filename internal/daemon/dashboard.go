package daemon

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/extensions/worker"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// The Dashboard feed mirrors pi-goui ui/activity.go, moved into the daemon so
// every client shares one scan: a single background loop owns the scan cache,
// the history ledger and the latest window. It scans only while at least one
// connection is subscribed, at most once per dashboardInterval and again
// when the daemon's local date changes. A subscriber gets the current
// snapshot at once (never waiting for a scan or Pi); dashboard.changed
// replaces it whenever its content changes. Calendar days are the daemon's.
var (
	dashboardInterval = time.Minute
	dashboardClock    = time.Now
	// dashboardScanner replaces the history scan when set (tests only).
	dashboardScanner func(ctx context.Context, cache session.ActivityCache, previous *session.ActivityWindow, now time.Time) (session.ActivityWindow, session.ActivityCache, error)
)

type dashboardFeed struct {
	s    *Server
	wake chan struct{}

	// Owned by the loop goroutine.
	path    string // snapshot file; its ledger is path+".ledger"
	temp    string // private directory removed on exit when no state dir is configured
	cache   session.ActivityCache
	checked time.Time // start of the last scan attempt

	mu       sync.Mutex // guards below; replies and events are enqueued under it
	subs     map[*peer]bool
	window   *session.ActivityWindow // latest known window (disk cache or scan)
	fresh    bool                    // window came from a successful scan of this daemon
	failed   bool                    // the last scan failed
	revision uint64
	shown    view.Dashboard // last published snapshot
}

func newDashboard(s *Server) *dashboardFeed {
	d := &dashboardFeed{s: s, wake: make(chan struct{}, 1), subs: map[*peer]bool{}}
	d.path = dashboardDiskPath(s.cfg.StateDir, s.cfg.AgentDir)
	s.wg.Add(1)
	go d.run()
	return d
}

func (d *dashboardFeed) kick() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// subscribe is idempotent. The reply is enqueued under mu, so it precedes
// every later dashboard.changed on this connection.
func (d *dashboardFeed) subscribe(p *peer, id uint64) {
	d.mu.Lock()
	d.publishLocked(dashboardClock()) // e.g. a new day since the last scan
	if p.ctx.Err() == nil {
		d.subs[p] = true
	}
	p.reply(id, d.shown, nil)
	d.mu.Unlock()
	d.kick()
}

func (d *dashboardFeed) unsubscribe(p *peer, id uint64) {
	d.mu.Lock()
	delete(d.subs, p)
	p.reply(id, nil, nil)
	d.mu.Unlock()
}

func (d *dashboardFeed) leave(p *peer) {
	d.mu.Lock()
	delete(d.subs, p)
	d.mu.Unlock()
}

func (d *dashboardFeed) wanted() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.subs) > 0
}

func (d *dashboardFeed) run() {
	defer d.s.wg.Done()
	defer func() {
		if d.temp != "" {
			_ = os.RemoveAll(d.temp)
		}
	}()
	ctx := d.s.ctx
	if d.path != "" { // a warm first paint; never a scan
		if w := loadActivityWindow(d.path, dashboardClock()); w != nil {
			d.mu.Lock()
			if d.window == nil {
				d.window = w
				d.publishLocked(dashboardClock())
			}
			d.mu.Unlock()
		}
	}
	for {
		if !d.wanted() {
			select {
			case <-ctx.Done():
				return
			case <-d.wake:
				continue
			}
		}
		now := dashboardClock()
		if wait := d.due(now); wait > 0 {
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-d.wake:
				t.Stop()
			case <-t.C:
			}
			continue
		}
		d.scan(ctx, now)
		if ctx.Err() != nil {
			return
		}
	}
}

// due is how long until the next scan may start: at once for the first scan,
// a new day or a clock that went backwards; otherwise after the interval.
func (d *dashboardFeed) due(now time.Time) time.Duration {
	if d.checked.IsZero() || now.Before(d.checked) || !sameActivityDate(d.checked, now) {
		return 0
	}
	wait := d.checked.Add(dashboardInterval).Sub(now)
	y, m, day := now.Date()
	return min(wait, time.Date(y, m, day+1, 0, 0, 0, 0, now.Location()).Sub(now))
}

func (d *dashboardFeed) scan(ctx context.Context, now time.Time) {
	d.checked = now
	d.mu.Lock()
	d.publishLocked(now) // a new day hides yesterday's statistics during the scan
	previous := d.window
	d.mu.Unlock()
	w, next, err := d.refresh(ctx, d.cache, previous, now)
	if ctx.Err() != nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil {
		d.failed = true // keep the last window
	} else {
		d.cache, d.window, d.fresh, d.failed = next, &w, true, false
	}
	d.publishLocked(dashboardClock())
}

// refresh merges a scan into the ledger and the first-paint snapshot, both in
// this daemon's private state (pi-goui ui/activity.go requestActivity).
func (d *dashboardFeed) refresh(ctx context.Context, cache session.ActivityCache, previous *session.ActivityWindow, now time.Time) (session.ActivityWindow, session.ActivityCache, error) {
	if dashboardScanner != nil {
		return dashboardScanner(ctx, cache, previous, now)
	}
	if d.path == "" {
		dir, err := os.MkdirTemp("", "mogu-dashboard-*")
		if err != nil {
			return session.ActivityWindow{}, cache, err
		}
		d.temp, d.path = dir, filepath.Join(dir, "activity.json")
	}
	path := d.path
	cache.ToolActivity = worker.HistoryUsage
	return cache.RefreshDashboard(ctx, d.s.cfg.AgentDir, path+".ledger", now, previous, func(w session.ActivityWindow) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Under the ledger lock, compare with the stored snapshot, not this
		// daemon's memory; never publish a stale time window.
		if stored := loadActivityWindow(path, dashboardClock()); stored != nil {
			sameDay := sameActivityDate(stored.AsOf, w.AsOf)
			if sameDay && sameActivityData(stored, &w) || !sameDay && stored.AsOf.After(w.AsOf) {
				return nil
			}
			if sameDay && stored.AsOf.After(w.AsOf) {
				w.AsOf = stored.AsOf
			}
		}
		return saveActivityWindow(path, w)
	})
}

// publishLocked computes the snapshot for now and, when its content changed,
// bumps the revision and sends it to every subscriber. A rescan that only
// moves the scan time publishes nothing.
func (d *dashboardFeed) publishLocked(now time.Time) {
	w := activityWindowAt(d.window, now)
	v := view.Dashboard{Failed: d.failed, Loading: !d.failed && (w == nil || w.Stats == nil)}
	if w != nil {
		v.Window = activityView(w)
		v.Stale = !d.fresh || w != d.window
	}
	if d.revision != 0 && sameDashboard(d.shown, v) {
		return
	}
	d.revision++
	v.Revision = d.revision
	d.shown = v
	msg := event(proto.EventDashboardChanged, v)
	for p := range d.subs {
		p.send(msg)
	}
}

// activityWindowAt keeps an old heatmap but drops statistics that are not for
// today: unknown days must not appear as zero-count days.
func activityWindowAt(w *session.ActivityWindow, now time.Time) *session.ActivityWindow {
	if w == nil || w.Stats == nil || (!now.Before(w.AsOf) && sameActivityDate(w.AsOf, now)) {
		return w
	}
	stale := *w
	stale.Stats = nil
	return &stale
}

func sameActivityData(a, b *session.ActivityWindow) bool {
	return a != nil && b != nil && a.Start.Equal(b.Start) && a.TodayIndex == b.TodayIndex &&
		a.Counts == b.Counts && reflect.DeepEqual(a.Stats, b.Stats)
}

// sameDashboard compares content, ignoring the revision and the scan time.
func sameDashboard(a, b view.Dashboard) bool {
	if a.Loading != b.Loading || a.Failed != b.Failed || a.Stale != b.Stale || (a.Window == nil) != (b.Window == nil) {
		return false
	}
	if a.Window == nil {
		return true
	}
	x, y := *a.Window, *b.Window
	x.AsOf, y.AsOf = 0, 0
	return reflect.DeepEqual(x, y)
}

func activityView(w *session.ActivityWindow) *view.ActivityWindow {
	v := &view.ActivityWindow{Start: w.Start.Format(time.DateOnly), TodayIndex: w.TodayIndex, Counts: w.Counts}
	if w.AsOf.IsZero() {
		v.Zone, _ = w.Start.Zone()
	} else {
		v.AsOf = w.AsOf.UnixMilli()
		v.Zone, _ = w.AsOf.Zone()
	}
	if s := w.Stats; s != nil {
		st := &view.DashboardStats{
			TodaySessions: s.TodaySessions, TodayTurns: s.TodayTurns, TodayProjects: s.TodayProjects, TodayTools: s.TodayTools,
			Models: activityCounts(s.Models), Projects: activityCounts(s.Projects),
			Input: s.Input, Output: s.Output, CacheRead: s.CacheRead, CacheWrite: s.CacheWrite,
			UsageRecorded: s.UsageRecorded, TokenKnown: uint8(s.TokenKnown),
		}
		if t := s.ActivityTotals; t != nil {
			st.ActivityTotals = &view.ActivityTotals{Sessions: t.Sessions, Projects: t.Projects}
		}
		for _, t := range s.ByWeeks {
			st.ByWeeks = append(st.ByWeeks, view.ActivityTotals{Sessions: t.Sessions, Projects: t.Projects})
		}
		if r := s.CacheHit; r != nil {
			hit := *r
			st.CacheHit = &hit
		}
		v.Stats = st
	}
	return v
}

func activityCounts(in []session.ActivityCount) []view.ActivityCount {
	if len(in) == 0 {
		return nil
	}
	out := make([]view.ActivityCount, len(in))
	for i, c := range in {
		out[i] = view.ActivityCount{Name: c.Name, Count: c.Count}
	}
	return out
}
