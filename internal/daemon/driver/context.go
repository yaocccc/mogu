package driver

import "github.com/yaocccc/mogu/internal/daemon/driver/contextdata"

type ContextBreakdown = contextdata.ContextBreakdown
type ContextTool = contextdata.ContextTool

// PrivateText applies the shared best-effort filter for plugin-visible text.
func PrivateText(s string) bool {
	return contextdata.PrivateText(s)
}
