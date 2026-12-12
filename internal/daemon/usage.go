package daemon

import (
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/yaocccc/mogu/internal/daemon/quota/claude"
	"github.com/yaocccc/mogu/internal/daemon/quota/codex"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// Plan usage mirrors pi-goui's sidebar quota (ui/codex.go, ui/sidebar.go):
// each provider is checked at most once per usagePollInterval, a failed
// check falls back to the private local cache, and the cached value is read
// at startup. Unlike pi-goui, nothing is fetched while no client is
// connected. Quotas belong to logins on the daemon host, not to sessions.
var (
	usagePollInterval = time.Minute
	// usageTransport replaces the HTTP transport of both clients when set
	// (tests only). Nil keeps the production transport.
	usageTransport http.RoundTripper
)

type usage struct {
	s    *Server
	cod  *codex.Client
	ant  *claude.Client
	wake [2]chan struct{} // one per provider loop; signalled on connect

	mu     sync.Mutex // guards the snapshots and plans; taken before s.mu
	codex  codex.Snapshot
	claude claude.Snapshot
	plans  []view.PlanQuota
}

func newUsage(s *Server) *usage {
	// The fallback cache lives in Mogu's own state directory; without one
	// (tests, embedded use) there is no disk cache at all.
	cache := ""
	if s.cfg.StateDir != "" {
		if dir, err := filepath.Abs(s.cfg.StateDir); err == nil {
			cache = filepath.Join(dir, "cache")
		}
	}
	u := &usage{s: s, cod: codex.New(s.cfg.AgentDir, cache), ant: claude.New(s.cfg.AgentDir, cache), plans: []view.PlanQuota{}}
	if usageTransport != nil {
		u.cod.SetTransport(usageTransport)
		u.ant.SetTransport(usageTransport)
	}
	for i := range u.wake {
		u.wake[i] = make(chan struct{}, 1)
	}
	return u
}

// start runs the provider loops until the server closes; Close cancels the
// requests in flight and waits for them through s.wg.
func (u *usage) start() {
	s := u.s
	s.wg.Go(func() {
		<-s.ctx.Done()
		u.cod.Close()
		u.ant.Close()
	})
	s.wg.Go(func() { u.loop(0, u.updateCodex) })
	s.wg.Go(func() { u.loop(1, u.updateClaude) })
}

// connected wakes loops that wait for a first client.
func (u *usage) connected() {
	for _, w := range u.wake {
		select {
		case w <- struct{}{}:
		default:
		}
	}
}

func (u *usage) loop(i int, update func(fetch bool)) {
	ctx := u.s.ctx
	update(false) // warm cache only
	for ctx.Err() == nil {
		if !u.active() {
			select {
			case <-ctx.Done():
				return
			case <-u.wake[i]:
				continue
			}
		}
		update(true)
		select {
		case <-ctx.Done():
			return
		case <-time.After(usagePollInterval):
		}
	}
}

func (u *usage) active() bool {
	u.s.mu.Lock()
	defer u.s.mu.Unlock()
	return len(u.s.peers) > 0
}

func (u *usage) updateCodex(fetch bool) {
	var s codex.Snapshot
	// Check every configured Codex override, including model-specific origins.
	if id, ok := u.cod.StartupIdentity("", ""); ok {
		var err error
		if fetch {
			s, err = u.cod.Fetch(id)
		}
		if !fetch || err != nil {
			s, _ = u.cod.LoadCached(id)
		}
	}
	if !fetch || u.s.ctx.Err() == nil {
		u.set(func() { u.codex = s })
	}
}

func (u *usage) updateClaude(fetch bool) {
	var s claude.Snapshot
	var err error
	if fetch {
		s, err = u.ant.Fetch()
	}
	if !fetch || err != nil {
		s = u.ant.LoadCached()
	}
	if !fetch || u.s.ctx.Err() == nil {
		u.set(func() { u.claude = s })
	}
}

// set applies a snapshot and broadcasts the whole list when it changed. The
// broadcast happens under u.mu, so it is ordered with usage.plans replies.
func (u *usage) set(apply func()) {
	u.mu.Lock()
	defer u.mu.Unlock()
	apply()
	plans := planQuotas(u.codex, u.claude)
	if reflect.DeepEqual(plans, u.plans) {
		return
	}
	u.plans = plans
	u.s.broadcast(proto.EventUsageChanged, proto.UsagePlans{Plans: plans})
}

// reply answers usage.plans under u.mu so a later usage.changed cannot be
// overtaken by an older reply on the same connection.
func (u *usage) reply(p *peer, id uint64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	p.reply(id, proto.UsagePlans{Plans: u.plans}, nil)
}

// planQuotas is pi-goui's displayQuota with Unix-millisecond reset times.
func planQuotas(cx codex.Snapshot, cl claude.Snapshot) []view.PlanQuota {
	plans := []view.PlanQuota{}
	if cx.LoggedIn {
		plans = append(plans, view.PlanQuota{Label: "Codex", Short: "Cx", RemainingPercent: cx.RemainingPercent, ResetAt: millis(cx.ResetAt), Credits: cx.Credits, UnlimitedCredits: cx.UnlimitedCredits})
	}
	if cl.LoggedIn {
		plans = append(plans, view.PlanQuota{Label: "Claude", Short: "Cl", RemainingPercent: cl.Weekly.RemainingPercent, ResetAt: millis(cl.Weekly.ResetAt)})
		for _, w := range cl.Models {
			plans = append(plans, view.PlanQuota{Label: printable(w.Name), RemainingPercent: w.RemainingPercent, ResetAt: millis(w.ResetAt)})
		}
	}
	return plans
}

func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// printable drops control characters from backend text.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}
