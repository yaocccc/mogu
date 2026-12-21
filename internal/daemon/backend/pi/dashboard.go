package pi

import (
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/activity"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// DashboardSource grants historical reads only to this registered driver,
// not a wrapper that happens to promote the method. No binding is needed.
func (d *Driver) DashboardSource(owner driver.Driver) (string, session.ActivitySource) {
	if d == nil || owner != d {
		return "", nil
	}
	return d.cfg.AgentDir, activity.Source{AgentDir: d.cfg.AgentDir}
}
