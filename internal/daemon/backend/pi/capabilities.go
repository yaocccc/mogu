package pi

import (
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/activity"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// StorageRoot gives assembly the pinned directory without copying startup
// arguments each time it checks native file authority.
func (d *Driver) StorageRoot() string { return d.cfg.AgentDir }

// DashboardSource grants historical reads only to this registered driver,
// not a wrapper that happens to promote the method. No binding is needed.
func (d *Driver) DashboardSource(owner driver.Driver) (string, session.ActivitySource) {
	if d == nil || owner != d {
		return "", nil
	}
	return d.cfg.AgentDir, activity.Source{AgentDir: d.cfg.AgentDir}
}

func (*Driver) ExecutionPolicy() driver.ExecutionPolicy {
	return driver.ExecutionPolicy{
		DeferNextSelection:   true,
		UnkeyedTurns:         true,
		PrimaryStopQueue:     true,
		DelayedHistoryStable: true,
		EOF:                  driver.FencedReleaseOnEOF,
		FenceCleanupFailure:  true,
		ResetFailureOnOpen:   true,
		RetireUnwatched:      true,
	}
}

// Capabilities reports the same instance ceiling for either execution path.
func Capabilities() driver.Capabilities {
	return driver.Capabilities{
		SetThinking: true, Images: true, Steer: true,
		Fork: true, Compact: true, CompactInstructions: true, CompactInPlace: true,
		Commands: true, LiveRename: true, Dequeue: true, FollowUp: true,

		RequireAppliedSelection: true,
	}
}
