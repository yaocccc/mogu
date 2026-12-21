package pi

import "github.com/yaocccc/mogu/internal/daemon/driver"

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
