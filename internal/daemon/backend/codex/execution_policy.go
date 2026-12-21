package codex

import "github.com/yaocccc/mogu/internal/daemon/driver"

func (*Driver) ExecutionPolicy() driver.ExecutionPolicy {
	return driver.ExecutionPolicy{
		LateTurnReceipt: true,
		EOF:             driver.ReleaseOnEOF,
	}
}
