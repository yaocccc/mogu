package codex

import (
	"maps"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/activity"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

var (
	_ driver.Driver                  = (*Driver)(nil)
	_ driver.ExecutionPolicyProvider = (*Driver)(nil)
	_ driver.PublicHistory           = (*Driver)(nil)
	_ driver.Forker                  = (*Driver)(nil)
	_ driver.TitleReader             = (*Driver)(nil)
	_ driver.CachedTitleReader       = (*Driver)(nil)
	_ driver.TurnEvidenceReader      = (*Driver)(nil)
	_ driver.AccountProvider         = (*Driver)(nil)
	_ driver.UsageProvider           = (*Driver)(nil)

	_ driver.Binding               = (*binding)(nil)
	_ driver.WriteBarrier          = (*binding)(nil)
	_ driver.IdleChecker           = (*binding)(nil)
	_ driver.BackgroundIdleChecker = (*binding)(nil)
	_ driver.TargetedStopper       = (*binding)(nil)
	_ driver.LiveHistoryReader     = (*binding)(nil)
	_ driver.LiveCatalog           = (*binding)(nil)
	_ driver.Compactor             = (*binding)(nil)
	_ driver.Forker                = (*binding)(nil)
	_ driver.Responder             = (*binding)(nil)
)

// StorageRoot returns the native scope's pinned path for duplicate detection
// and preview exclusion, without resolving a configured symlink again.
func (d *Driver) StorageRoot() string { return d.scope.Root() }

// DirectoryTrustScope opts only this registered adapter into Mogu approval
// trust (global trustAll/trustedDirectories first, then backendTrust.codex,
// plus in-memory per-session trust). The binding marks supported requests
// with CanApproveOnce and rechecks them on Answer.
func (d *Driver) DirectoryTrustScope(owner driver.Driver) string {
	if d != nil && owner == d {
		return "codex"
	}
	return ""
}

func (*Driver) ExecutionPolicy() driver.ExecutionPolicy {
	return driver.ExecutionPolicy{
		LateTurnReceipt: true,
		EOF:             driver.ReleaseOnEOF,
	}
}

// DashboardSource grants historical reads only to this registered driver,
// not a wrapper that happens to promote the method. No binding is needed.
func (d *Driver) DashboardSource(owner driver.Driver) (string, session.ActivitySource) {
	if d == nil || owner != d {
		return "", nil
	}
	return d.Namespace(), activity.Source{Home: d.DashboardHome}
}

// Codex rust-v0.177.1: core/src/tools/spec_plan.rs gates registration.
// shell_tool controls exec_command and write_stdin together; disabling
// unified_exec alone would still leave one-shot command execution.
var toolOverrides = map[string]struct {
	key   string
	value any
}{
	"web_search":         {"web_search", "disabled"},
	"update_plan":        {"tools.update_plan.enabled", false},
	"request_user_input": {"tools.experimental_request_user_input.enabled", false},
	"view_image":         {"features.view_image", false},
	"shell_tool":         {"features.shell_tool", false},
}

// ToolNames lists only the native switches supported by this adapter.
func ToolNames() []string { return slices.Sorted(maps.Keys(toolOverrides)) }

// Capabilities reports the instance ceiling for the native app server.
func Capabilities() driver.Capabilities {
	return driver.Capabilities{
		SetThinking: true, Images: true, Steer: true,
		Fork: true, Compact: true,
	}
}
