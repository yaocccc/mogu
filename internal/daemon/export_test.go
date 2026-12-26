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

// UsageActiveCount reports how many usage pollers currently have active demand.
func (s *Server) UsageActiveCount() int {
	if s.usage == nil {
		return 0
	}
	s.usage.mu.Lock()
	defer s.usage.mu.Unlock()
	n := 0
	for i := range s.usage.parts {
		if s.usage.parts[i].active != nil {
			n++
		}
	}
	return n
}

// SetConfigHome overrides this test daemon's reported home directory without mutating HOME.
func SetConfigHome(cfg *Config, dir string) {
	cfg.homeDir = dir
}

// SetNotificationTransport intercepts this test daemon's plugin HTTP requests.
func SetNotificationTransport(cfg *Config, rt http.RoundTripper) {
	cfg.notificationTransport = rt
}

// SetConfigUsage overrides this test daemon's quota transport and poll interval.
func SetConfigUsage(cfg *Config, rt http.RoundTripper, interval time.Duration) {
	cfg.usageTransport, cfg.usagePollInterval = rt, interval
}

// SetConfigDashboard overrides this test daemon's dashboard scan, clock and interval.
func SetConfigDashboard(cfg *Config, scan DashboardScanner, clock func() time.Time, interval time.Duration) {
	cfg.dashboardScanner, cfg.dashboardClock, cfg.dashboardInterval = scan, clock, interval
}

// SetConfigModelProbeBudgets overrides this test daemon's route catalog probe deadlines.
func SetConfigModelProbeBudgets(cfg *Config, probe, selected time.Duration) {
	cfg.modelProbeBudget, cfg.selectedModelProbeBudget = probe, selected
}

// SetRouteControlTimeout overrides this test daemon's abort/idle control timeout.
func SetRouteControlTimeout(cfg *Config, d time.Duration) {
	cfg.routeControlTimeout = d
}

// SetReceiptRetryDelay overrides this test daemon's initial ledger receipt retry delay.
func SetReceiptRetryDelay(cfg *Config, d time.Duration) {
	cfg.receiptRetryDelay = d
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
