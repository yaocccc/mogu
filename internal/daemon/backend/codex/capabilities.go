package codex

import "github.com/yaocccc/mogu/internal/daemon/driver"

// Capabilities reports the instance ceiling for the native app server.
func Capabilities() driver.Capabilities {
	return driver.Capabilities{
		SetModel: true, SetThinking: true, Images: true, Steer: true,
		Approval: true, Fork: true, Compact: true,
	}
}
