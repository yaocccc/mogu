package agy

import (
	"github.com/yaocccc/mogu/internal/daemon/backend/agy/store"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

var (
	_ driver.Driver                  = (*Driver)(nil)
	_ driver.ExecutionPolicyProvider = (*Driver)(nil)
	_ driver.PublicHistory           = (*Driver)(nil)
	_ driver.DirectoryTrustProvider  = (*Driver)(nil)
	_ driver.CachedTitleReader       = (*Driver)(nil)
	_ driver.UsageProvider           = (*Driver)(nil)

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

// Capabilities reports the explicit ceiling for the Antigravity CLI adapter.
// Unsupported capabilities (fork, compact, commands) stay false.
func Capabilities() driver.Capabilities {
	return driver.Capabilities{
		Steer:                   true,
		SetThinking:             true,
		Images:                  true,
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

// DirectoryTrustScope opts only this registered adapter into Mogu approval
// trust (global trustAll/trustedDirectories first, then backendTrust.agy,
// plus in-memory per-session trust). The binding marks unambiguous one-time
// permission requests with CanApproveOnce and rechecks them on Answer without
// ever sending allow_always.
func (d *Driver) DirectoryTrustScope(owner driver.Driver) string {
	if d != nil && owner == d {
		return store.Kind
	}
	return ""
}

// PublicRecord authorizes branch-authenticated conversation text for handoff.
func (d *Driver) PublicRecord(k driver.NativeKey, r driver.Record) bool {
	return d.store.Scope().Check(k) == nil &&
		(r.Role == "user" || r.Role == "assistant") &&
		r.Text != ""
}
