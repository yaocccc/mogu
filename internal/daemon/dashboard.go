package daemon

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// All clients share one dashboard scan. A single background loop owns
// the history ledger and latest window. It scans only while at least one
// connection is subscribed, at most once per dashboardInterval and again
// when the daemon's local date changes. A subscriber gets the current
// snapshot at once (never waiting for a scan or writer); dashboard.changed
// replaces it whenever its content changes. Calendar days are the daemon's.
var (
	dashboardInterval = time.Minute
	dashboardClock    = time.Now
	// dashboardScanner replaces the history scan when set (tests only).
	dashboardScanner func(ctx context.Context, cache session.ActivityCache, previous *session.ActivityWindow, now time.Time) (session.ActivityWindow, error)
)

type dashboardFeed struct {
	s       *Server
	wake    chan struct{}
	sources []session.DashboardSource

	// Owned by the loop goroutine.
	path    string    // first-paint snapshot for this source set
	temp    string    // private directory removed on exit when no state dir is configured
	checked time.Time // start of the last scan attempt

	mu       sync.Mutex              // guards below; replies and events are enqueued under it
	subs     map[*peer]bool          // value: wants history scans (false = passive)
	window   *session.ActivityWindow // latest known window (disk cache or scan)
	usageRev string                  // tool projections used by the current scan
	fresh    bool                    // window came from a successful scan of this daemon
	failed   bool                    // the last scan failed
	revision uint64
	shown    view.Dashboard // last published snapshot
}

func newDashboard(s *Server) *dashboardFeed {
	d := &dashboardFeed{s: s, wake: make(chan struct{}, 1), subs: map[*peer]bool{}}
	d.path, d.sources = dashboardSources(s)
	s.wg.Go(d.run)
	return d
}

func (d *dashboardFeed) now() time.Time {
	if d.s != nil && d.s.cfg.dashboardClock != nil {
		return d.s.cfg.dashboardClock()
	}
	return dashboardClock()
}

func (d *dashboardFeed) interval() time.Duration {
	if d.s != nil && d.s.cfg.dashboardInterval > 0 {
		return d.s.cfg.dashboardInterval
	}
	return dashboardInterval
}

func (d *dashboardFeed) customScanner() func(ctx context.Context, cache session.ActivityCache, previous *session.ActivityWindow, now time.Time) (session.ActivityWindow, error) {
	if d.s != nil && d.s.cfg.dashboardScanner != nil {
		return d.s.cfg.dashboardScanner
	}
	return dashboardScanner
}

func (d *dashboardFeed) kick() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// subscribe is idempotent; repeating it switches between a full and a
// passive subscription. The reply is enqueued under mu, so it precedes
// every later dashboard.changed on this connection.
func (d *dashboardFeed) subscribe(p *peer, id uint64, history bool) {
	d.mu.Lock()
	d.publishLocked(d.now()) // e.g. a new day since the last scan
	if p.ctx.Err() == nil {
		d.subs[p] = history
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
	for _, history := range d.subs {
		if history {
			return true
		}
	}
	return false
}

func (d *dashboardFeed) run() {
	defer func() {
		if d.temp != "" {
			_ = os.RemoveAll(d.temp)
		}
	}()
	ctx := d.s.ctx
	if d.path != "" { // a warm first paint; never a scan
		if w := loadActivityWindow(d.path, d.now()); w != nil {
			d.mu.Lock()
			if d.window == nil {
				d.window = w
				d.publishLocked(d.now())
			}
			d.mu.Unlock()
		}
	}
	for ctx.Err() == nil {
		var tick <-chan time.Time
		if d.wanted() {
			now := d.now()
			wait := d.due(now)
			if wait <= 0 {
				d.scan(ctx, now)
				continue
			}
			tick = time.After(wait)
		}
		select {
		case <-ctx.Done():
			return
		case <-d.wake:
		case <-tick:
		}
	}
}

// The feed shares a projection snapshot. Reordering stores or adding a
// second instance with identical rules must not reschedule a scan. Receipts
// use only their own source revision, never this aggregate.
func (d *dashboardFeed) usageRevision(views *toolview.Registry) string {
	var revisions []string
	for _, source := range d.sources {
		if reader, ok := source.Reader.(session.ToolActivitySource); ok {
			if rev := views.UsageRevision(reader.ToolActivityKind()); rev != "" {
				revisions = append(revisions, rev)
			}
		}
	}
	slices.Sort(revisions)
	return strings.Join(slices.Compact(revisions), "\x00")
}

func (d *dashboardFeed) usageChanged() bool {
	return d.usageRev != d.usageRevision(d.s.plugins.toolViews())
}

// Card changes alone never wait for or trigger a history scan.
func (d *dashboardFeed) refreshPluginCards() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.usageChanged() {
		d.kick()
	}
	if len(d.subs) != 0 {
		cards, meters := d.s.dashboardCards()
		if !samePluginCards(d.shown, cards, meters) {
			d.publishWithCardsLocked(d.now(), cards, meters)
		}
	}
}

// due is how long until the next scan may start: at once for the first scan,
// a tool usage change, a new day or a clock reversal; otherwise after the interval.
func (d *dashboardFeed) due(now time.Time) time.Duration {
	if d.usageChanged() || d.checked.IsZero() || now.Before(d.checked) || !sameActivityDate(d.checked, now) {
		return 0
	}
	wait := d.checked.Add(d.interval()).Sub(now)
	y, m, day := now.Date()
	return min(wait, time.Date(y, m, day+1, 0, 0, 0, 0, now.Location()).Sub(now))
}

func (d *dashboardFeed) scan(ctx context.Context, now time.Time) {
	d.checked = now
	d.mu.Lock()
	views := d.s.plugins.toolViews()
	if rev := d.usageRevision(views); rev != d.usageRev {
		// Replay unchanged files only when their projection changes. The
		// ledger's durable observations survive a change of rules.
		d.usageRev, d.fresh = rev, false
	}
	cache := session.ActivityCache{ToolActivity: toolActivity(views)}
	d.publishLocked(now) // a new day hides yesterday's statistics during the scan
	previous := d.window
	d.mu.Unlock()
	w, err := d.refresh(ctx, cache, previous, now)
	if ctx.Err() != nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.usageChanged() {
		return // superseded during the scan; due will schedule a replay
	}
	if err != nil {
		d.failed = true // keep the last window
	} else {
		d.window, d.fresh, d.failed = &w, true, false
	}
	d.publishLocked(d.now())
}

// refresh merges a scan into the daemon's ledger and first-paint snapshot.
func (d *dashboardFeed) refresh(ctx context.Context, cache session.ActivityCache, previous *session.ActivityWindow, now time.Time) (session.ActivityWindow, error) {
	if scan := d.customScanner(); scan != nil {
		return scan(ctx, cache, previous, now)
	}
	if d.path == "" {
		dir, err := os.MkdirTemp("", "mogu-dashboard-*")
		if err != nil {
			return session.ActivityWindow{}, err
		}
		d.temp, d.path = dir, filepath.Join(dir, "activity.json")
	}
	path := d.path
	sources := slices.Clone(d.sources)
	for i := range sources {
		sources[i].Ledger = filepath.Join(filepath.Dir(path), sources[i].Ledger)
	}
	w, _, err := cache.RefreshSources(ctx, sources, now, func(w session.ActivityWindow) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Under the ledger lock, compare with the stored snapshot, not this
		// daemon's memory; never publish a stale time window.
		if stored := loadActivityWindow(path, d.now()); stored != nil {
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
	return w, err
}

// publishLocked computes the snapshot for now and, when its content changed,
// bumps the revision and sends it to every subscriber. A rescan that only
// moves the scan time publishes nothing.
func (d *dashboardFeed) publishLocked(now time.Time) {
	cards, meters := d.s.dashboardCards()
	d.publishWithCardsLocked(now, cards, meters)
}

func (d *dashboardFeed) publishWithCardsLocked(now time.Time, cards []view.PluginCard, meters []view.PluginMeterCard) {
	w := activityWindowAt(d.window, now)
	// Without sources only passive subscribers exist; history never loads.
	failed := d.failed || len(d.sources) == 0
	v := view.Dashboard{Failed: failed, Loading: !failed && (w == nil || w.Stats == nil)}
	v.PluginCards, v.PluginMeters = cards, meters
	if w != nil {
		v.Window = activityView(w)
		v.Stale = !d.fresh || w != d.window || d.usageChanged()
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

func samePluginCards(a view.Dashboard, cards []view.PluginCard, meters []view.PluginMeterCard) bool {
	return reflect.DeepEqual(a.PluginCards, cards) && reflect.DeepEqual(a.PluginMeters, meters)
}

// sameDashboard compares content, ignoring the revision and the scan time.
func sameDashboard(a, b view.Dashboard) bool {
	if !samePluginCards(a, b.PluginCards, b.PluginMeters) ||
		a.Loading != b.Loading || a.Failed != b.Failed || a.Stale != b.Stale || (a.Window == nil) != (b.Window == nil) {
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
	zoneTime := w.AsOf
	if zoneTime.IsZero() {
		zoneTime = w.Start
	} else {
		v.AsOf = zoneTime.UnixMilli()
	}
	v.Zone, _ = zoneTime.Zone()
	if s := w.Stats; s != nil {
		st := &view.DashboardStats{
			TodaySessions: s.TodaySessions, TodayTurns: s.TodayTurns, TodayProjects: s.TodayProjects, TodayTools: s.TodayTools,
			Models: activityCounts(s.Models), Projects: activityCounts(s.Projects),
			Input: s.Input, Output: s.Output, CacheRead: s.CacheRead, CacheWrite: s.CacheWrite,
			UsageRecorded: s.UsageRecorded, TokenKnown: uint8(s.TokenKnown),
		}
		if t := s.ActivityTotals; t != nil {
			st.ActivityTotals = new(view.ActivityTotals(*t))
		}
		for _, t := range s.ByWeeks {
			st.ByWeeks = append(st.ByWeeks, view.ActivityTotals(t))
		}
		if r := s.CacheHit; r != nil {
			st.CacheHit = new(*r)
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
		out[i] = view.ActivityCount(c)
	}
	return out
}
