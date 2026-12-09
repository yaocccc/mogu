package daemon

import (
	"context"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/session"
)

// DashboardScanner replaces the Dashboard's history scan.
type DashboardScanner = func(ctx context.Context, cache session.ActivityCache, previous *session.ActivityWindow, now time.Time) (session.ActivityWindow, session.ActivityCache, error)

// SetDashboard replaces the scan (nil keeps the real one), the clock (nil
// keeps time.Now) and the rescan interval for servers created afterwards.
// Restore after those servers are closed.
func SetDashboard(scan DashboardScanner, clock func() time.Time, interval time.Duration) (restore func()) {
	oldScan, oldClock, oldInterval := dashboardScanner, dashboardClock, dashboardInterval
	dashboardScanner, dashboardInterval = scan, interval
	if clock != nil {
		dashboardClock = clock
	}
	return func() { dashboardScanner, dashboardClock, dashboardInterval = oldScan, oldClock, oldInterval }
}
