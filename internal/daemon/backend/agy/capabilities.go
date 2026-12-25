package agy

import (
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

var (
	_ driver.Driver                  = (*Driver)(nil)
	_ driver.ExecutionPolicyProvider = (*Driver)(nil)
	_ driver.PublicHistory           = (*Driver)(nil)
	_ driver.CachedTitleReader       = (*Driver)(nil)

	_ driver.Binding               = (*binding)(nil)
	_ driver.RequestRunner         = (*binding)(nil)
	_ driver.LiveHistoryReader     = (*binding)(nil)
	_ driver.LiveCatalog           = (*binding)(nil)
	_ driver.IdleChecker           = (*binding)(nil)
	_ driver.BackgroundIdleChecker = (*binding)(nil)
	_ driver.NextChecker           = (*binding)(nil)
	_ driver.TargetedStopper       = (*binding)(nil)
	_ driver.Responder             = (*binding)(nil)
	_ driver.InitialStateProvider  = (*binding)(nil)
)

// Capabilities reports the explicit v1 ceiling for the Antigravity CLI adapter.
// Unsupported capabilities (images, steer, fork, compact, commands) stay false.
func Capabilities() driver.Capabilities {
	return driver.Capabilities{
		SetThinking:             true,
		RemoteModelCatalog:      true,
		RequireVerifiedSettings: true,
	}
}

// ExecutionPolicy declares process-group cleanup fencing on unexpected exit.
func (*Driver) ExecutionPolicy() driver.ExecutionPolicy {
	return driver.ExecutionPolicy{
		EOF:                 driver.FencedReleaseOnEOF,
		FenceCleanupFailure: true,
	}
}

// StorageRoot returns the pinned canonical native storage directory.
func (d *Driver) StorageRoot() string { return d.store.Scope().Root() }

// SupportsDirectoryTrust opts in only this registered adapter. The binding
// marks unambiguous one-time permission requests with CanApproveOnce and
// rechecks them on Answer without ever sending allow_always.
func (d *Driver) SupportsDirectoryTrust(owner driver.Driver) bool {
	return d != nil && owner == d
}

// PublicRecord authorizes branch-authenticated conversation text for handoff.
func (d *Driver) PublicRecord(k driver.NativeKey, r driver.Record) bool {
	return d.store.Scope().Check(k) == nil &&
		(r.Role == "user" || r.Role == "assistant") &&
		r.Text != ""
}
