package pi

import "github.com/yaocccc/mogu/internal/daemon/driver"

var (
	_ driver.Driver                  = (*Driver)(nil)
	_ driver.ExecutionPolicyProvider = (*Driver)(nil)
	_ driver.PublicHistory           = (*Driver)(nil)
	_ driver.DraftStore              = (*Driver)(nil)
	_ driver.Forker                  = (*Driver)(nil)
	_ driver.LiveCatalogContext      = (*Driver)(nil)
	_ driver.MutationFencer          = (*Driver)(nil)
	_ driver.CachedTitleReader       = (*Driver)(nil)
	_ driver.IdleProver              = (*Driver)(nil)
	_ driver.AccountProvider         = (*Driver)(nil)
	_ driver.UsageProvider           = (*Driver)(nil)

	_ driver.Binding                = (*binding)(nil)
	_ driver.WriteBarrier           = (*binding)(nil)
	_ driver.InputRecoverer         = (*binding)(nil)
	_ driver.IdleChecker            = (*binding)(nil)
	_ driver.NextChecker            = (*binding)(nil)
	_ driver.InitialLeafProvider    = (*binding)(nil)
	_ driver.InitialStateProvider   = (*binding)(nil)
	_ driver.LiveHistoryReader      = (*binding)(nil)
	_ driver.LiveCatalog            = (*binding)(nil)
	_ driver.CommandSource          = (*binding)(nil)
	_ driver.TurnWatermarker        = (*binding)(nil)
	_ driver.DelegationToolProvider = (*binding)(nil)
	_ driver.Compactor              = (*binding)(nil)
	_ driver.Forker                 = (*binding)(nil)
	_ driver.Responder              = (*binding)(nil)
)

// StorageRoot gives assembly the pinned directory without copying startup
// arguments each time it checks native file authority.
func (d *Driver) StorageRoot() string { return d.cfg.AgentDir }

func (*Driver) ExecutionPolicy() driver.ExecutionPolicy {
	return driver.ExecutionPolicy{
		UnkeyedTurns:        true,
		SpontaneousRuns:     true,
		WaitForAbort:        true,
		EOF:                 driver.FencedReleaseOnEOF,
		FenceCleanupFailure: true,
		RetireUnwatched:     true,
	}
}

// Capabilities reports the same instance ceiling for either execution path.
func Capabilities() driver.Capabilities {
	return driver.Capabilities{
		SetThinking: true, Images: true, Steer: true,
		Fork: true, Compact: true, CompactInstructions: true,
		Commands: true,

		RequireVerifiedSettings: true,
	}
}
