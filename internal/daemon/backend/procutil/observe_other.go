//go:build !linux && !darwin

package procutil

// ObserveExit waits for done on platforms without non-reaping leader-exit watches.
func ObserveExit(_ int, done <-chan struct{}) error {
	<-done
	return nil
}
