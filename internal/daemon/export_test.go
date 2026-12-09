package daemon

import (
	"errors"
	"net/http"
	"sync"
	"time"

	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
)

// FailLeaseRelease makes the next n mutation lease releases fail without
// releasing (a registry that is temporarily busy) and shortens the retry delay.
func FailLeaseRelease(n int, retry time.Duration) (restore func()) {
	var mu sync.Mutex
	close, delay := leaseClose, leaseRetryDelay
	leaseClose = func(l *rpc.SessionLease) error {
		mu.Lock()
		fail := n > 0
		n--
		mu.Unlock()
		if fail {
			return errors.New("session registry is busy; retry the operation")
		}
		return close(l)
	}
	leaseRetryDelay = retry
	return func() { leaseClose, leaseRetryDelay = close, delay }
}

// Daemon tests never reach the quota endpoints: unless a test installs its
// own transport, every plan usage request fails locally.
func init() {
	usageTransport = blockedTransport{}
}

type blockedTransport struct{}

func (blockedTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("network blocked in daemon tests")
}

// SetUsage replaces the quota transport and poll interval for servers created
// afterwards. Restore after those servers are closed.
func SetUsage(rt http.RoundTripper, interval time.Duration) (restore func()) {
	oldRT, oldInterval := usageTransport, usagePollInterval
	usageTransport, usagePollInterval = rt, interval
	return func() { usageTransport, usagePollInterval = oldRT, oldInterval }
}

// SetWorkerTranscriptTimeout shortens Worker recording reads.
func SetWorkerTranscriptTimeout(d time.Duration) (restore func()) {
	old := workerTranscriptTimeout
	workerTranscriptTimeout = d
	return func() { workerTranscriptTimeout = old }
}

// SetFastTimeout shortens Codex mode calls (outcome-unknown tests).
func SetFastTimeout(d time.Duration) (restore func()) {
	old := fastTimeout
	fastTimeout = d
	return func() { fastTimeout = old }
}

// ProjectsTemp reports the temporary project list directory ("" when none).
func (s *Server) ProjectsTemp() string {
	s.projectsMu.Lock()
	defer s.projectsMu.Unlock()
	return s.projectsTemp
}
