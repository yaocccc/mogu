package daemon

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/maputil"
)

// PeerOutCap exposes the per-connection outbound queue capacity for backlog tests.
const PeerOutCap = peerOutCap

// StopDiscovery waits for the fixture's background scanner to exit.
func (s *Server) StopDiscovery() { s.scanner.Close() }

// SubscriberCount observes a view without subscribing or resetting its grace timer.
func (s *Server) SubscriberCount(id string) (int, bool) {
	h := s.lookupHandle(id)
	if h == nil {
		return 0, false
	}
	return askActor(s.ctx, h, func() int { return len(h.subs) })
}

func (s *Server) RecordedDelegateReport(child, text string) bool {
	h := s.recoveryHandle(child)
	if h == nil {
		return false
	}
	recorded, ok := askActor(s.ctx, h, func() bool {
		n := h.routes.notice
		return n != nil && n.lastReport != nil && *n.lastReport == reportDigest(text)
	})
	return ok && recorded
}

// PendingDelegateWake observes admission before the fake parent releases its ACK.
func (s *Server) PendingDelegateWake(id string) bool {
	h := s.lookupHandle(id)
	if h == nil {
		return false
	}
	waiting, ok := askActor(s.ctx, h, func() bool { return h.routes.wakeReady != nil })
	return ok && waiting
}

// PendingPiHistory distinguishes a skipped frame from the gap already opened
// by turn start. Only a newer proof can clear the new sequence.
func (s *Server) PendingPiHistory(id string) (uint64, bool) {
	h := s.lookupHandle(id)
	if h == nil {
		return 0, false
	}
	return askActor(s.ctx, h, func() uint64 { return h.pendingHistorySeq })
}

// SessionRefreshIdle observes settlement without triggering another read.
// Live rows can already have the final count before verified history takes over.
func (s *Server) SessionRefreshIdle(id string) bool {
	h := s.lookupHandle(id)
	if h == nil {
		return false
	}
	idle, ok := askActor(s.ctx, h, func() bool {
		r := &h.routes
		return r.history == (historyRead{}) && h.pendingHistorySeq == 0
	})
	return ok && idle
}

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

// ProjectsTemp reports the temporary project list directory ("" when none).
func (s *Server) ProjectsTemp() string {
	s.projectsMu.Lock()
	defer s.projectsMu.Unlock()
	return s.projectsTemp
}

func InstallAcceptedWriteFailure(s *Server) { InstallReviewFault(s, "write-failure", "accepted") }

type tailGate struct {
	routeLedger
	mu      sync.Mutex
	held    chan struct{}
	waiting chan struct{}
}

func (l *tailGate) CheckTail(ctx context.Context, id string) error {
	l.mu.Lock()
	held, waiting := l.held, l.waiting
	l.mu.Unlock()
	if held != nil {
		waiting <- struct{}{}
		<-held
	}
	return l.routeLedger.CheckTail(ctx, id)
}

// InstallTailGate returns a function that makes the tail checks from then on
// wait, as a read of a slow index would. That function returns a channel that
// reports each waiting check, and the release for all of them.
func InstallTailGate(s *Server) func() (waiting <-chan struct{}, release func()) {
	l := &tailGate{routeLedger: s.ledger}
	s.ledger = l
	return func() (<-chan struct{}, func()) {
		held, waiting := make(chan struct{}), make(chan struct{}, 16)
		l.mu.Lock()
		l.held, l.waiting = held, waiting
		l.mu.Unlock()
		return waiting, sync.OnceFunc(func() { close(held) })
	}
}

// DashboardScanner replaces the Dashboard's history scan.
type DashboardScanner = func(ctx context.Context, cache session.ActivityCache, previous *session.ActivityWindow, now time.Time) (session.ActivityWindow, error)

// SetModelProbeBudgets overrides the route catalog probe deadlines for a test.
func SetModelProbeBudgets(t *testing.T, probe, selected time.Duration) {
	t.Helper()
	oldProbe, oldSelected := modelProbeBudget, selectedModelProbeBudget
	modelProbeBudget, selectedModelProbeBudget = probe, selected
	t.Cleanup(func() {
		modelProbeBudget, selectedModelProbeBudget = oldProbe, oldSelected
	})
}

// SetDashboard replaces the scan (nil keeps the real one), the clock (nil
// keeps time.Now) and the rescan interval for servers created afterwards.
// Restore after those servers are closed.
func SetDashboard(scan DashboardScanner, clock func() time.Time, interval time.Duration) (restore func()) {
	oldScan, oldClock, oldInterval := dashboardScanner, dashboardClock, dashboardInterval
	dashboardScanner, dashboardInterval = scan, interval
	if clock != nil {
		dashboardClock = clock
	}
	return func() { dashboardScanner, dashboardClock, dashboardInterval = oldScan, oldClock, oldInterval }
}
