package daemon

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/maputil"
)

// HoldWriterCleanup simulates an unresolved local writer shutdown. Until
// the key is known, blockedRouteWriter fences the entire backend instance.
func HoldWriterCleanup(t *testing.T, s *Server, instance string) func() {
	t.Helper()
	w := &execution.Session{}
	s.mu.Lock()
	maputil.Put(&s.routeCleanup, w, instance)
	s.mu.Unlock()
	release := func() {
		s.mu.Lock()
		delete(s.routeCleanup, w)
		s.mu.Unlock()
	}
	t.Cleanup(release)
	return release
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

// SetNotificationTransport intercepts this test daemon's plugin HTTP requests.
func SetNotificationTransport(cfg *Config, rt http.RoundTripper) {
	cfg.notificationTransport = rt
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
