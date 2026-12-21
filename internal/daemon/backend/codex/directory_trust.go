package codex

import "github.com/yaocccc/mogu/internal/daemon/driver"

// SupportsDirectoryTrust opts in only this registered adapter. The binding
// marks supported requests with CanApproveOnce and rechecks them on Answer.
func (d *Driver) SupportsDirectoryTrust(owner driver.Driver) bool {
	return d != nil && owner == d
}
