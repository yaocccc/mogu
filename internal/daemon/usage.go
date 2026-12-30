package daemon

import (
	"context"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

var (
	usagePollInterval = time.Minute
	usageTransport    http.RoundTripper // Quota transport override for tests
)

// A group owns one request, not one settings row. Only a backend response
// can introduce items; the provider list alone says nothing about logins.
type usageGroup struct {
	instanceID, provider string
	short                string
	shortConfigured      bool
	reader               driver.UsageProvider
	items                []usageItem
}

type usageSource struct {
	InstanceID string `json:"instanceId"`
	Provider   string `json:"provider"`
	Item       string `json:"item"`
}

type usageItem struct {
	usageSource
	Label string `json:"label"`
}

var (
	usageItemKey      = regexp.MustCompile(`^[A-Za-z0-9._-]{1,96}$`)
	privateUsageLabel = regexp.MustCompile(`(?i)[@/\\]|[a-z0-9]{32,}|\b(bearer |sk-|token=)`)
)

// Only keep a bounded public display name. Fall back to the public key for
// path-, email- or token-like names, including when restoring settings.
func usageLabel(label, item string) string {
	label = strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, label))
	if label == "" || len(label) > 256 || privateUsageLabel.MatchString(label) {
		return item
	}
	return label
}

func (s *Server) usageItems() []usageItem {
	if s.usage == nil {
		return nil
	}
	s.usage.mu.Lock()
	defer s.usage.mu.Unlock()
	var items []usageItem
	for _, group := range s.usageGroups {
		items = append(items, group.items...)
	}
	return items
}

// Accounts poll per instance; quotas poll per instance and provider. Neither
// the number of consumers nor a plugin reload creates additional loops.
func (s *Server) initUsage() {
	instances := s.backends.Instances()
	for _, instance := range instances {
		p, ok := instance.Driver.(driver.UsageProvider)
		if !ok || s.cfg.NoPlanUsage {
			continue
		}
		for _, provider := range p.UsageProviders() {
			group := usageGroup{
				instanceID:      instance.ID,
				provider:        provider,
				short:           instance.Short,
				shortConfigured: instance.ShortConfigured,
				reader:          p,
			}
			for _, item := range s.savedUsage {
				if item.InstanceID == instance.ID && item.Provider == provider && usageItemKey.MatchString(item.Item) {
					item.Label = usageLabel(item.Label, item.Item)
					group.items = append(group.items, item)
				}
			}
			s.usageGroups = append(s.usageGroups, group)
		}
	}
	s.savedUsage = nil
	s.usage = newUsageFeed(s.ctx, len(s.usageGroups), proto.EventUsageChanged,
		func(rows []view.PlanQuota) any { return proto.UsagePlans{Plans: rows} }, s.projectQuotaLocked)
	s.usage.onRows = s.usageRowsLocked
	s.accounts = newUsageFeed(s.ctx, len(instances), proto.EventAccountsChanged,
		func(rows []view.Account) any { return proto.Accounts{Accounts: rows} }, nil)
	for i := range s.usageGroups {
		s.wg.Go(func() { s.usage.poll(i, s.usageGroups[i].readPlans) })
	}
	for i, instance := range instances {
		if p, ok := instance.Driver.(driver.AccountProvider); ok {
			s.wg.Go(func() {
				s.accounts.poll(i, func(ctx context.Context) []view.Account {
					return readAccounts(ctx, instance, p)
				})
			})
		}
	}
	s.refreshQuota()
}

// A failed read clears only this group's values. Login-scoped fallback
// caches are the driver's responsibility: the daemon cannot verify a login.
// Failure is nil; a successful report, even of no items, is non-nil.
func (g *usageGroup) readPlans(ctx context.Context) []view.PlanQuota {
	plans, err := g.reader.UsageFor(ctx, g.provider)
	if err != nil {
		return nil
	}
	rows := []view.PlanQuota{}
	for _, v := range plans {
		if v.Provider != g.provider || !usageItemKey.MatchString(v.Item) {
			continue
		}
		short := v.Short
		if g.shortConfigured && g.short != "" && (v.RemainingPercent != nil || v.Short != "") {
			short = g.short
		}
		rows = append(rows, view.PlanQuota{
			InstanceID: g.instanceID, Provider: v.Provider, Item: v.Item, Label: v.Label, Short: short, Logo: v.Logo,
			WindowMinutes: v.WindowMinutes, RemainingPercent: v.RemainingPercent, ResetAt: v.ResetAt,
			Credits: v.Credits, UnlimitedCredits: v.UnlimitedCredits,
		})
	}
	return rows
}

func readAccounts(ctx context.Context, instance driver.Instance, p driver.AccountProvider) []view.Account {
	accounts, err := p.Accounts(ctx)
	if err != nil {
		return nil
	}
	var rows []view.Account
	for _, v := range accounts {
		rows = append(rows, view.Account{
			InstanceID: instance.ID, Driver: instance.Kind, Provider: v.Provider,
			Type: v.Type, Username: v.Username,
		})
	}
	return rows
}

// A failed read (nil) clears live values, not the last known settings keys:
// a transient outage must not strand disabled items. A successful report,
// even an empty one, replaces the entire group in the backend's order.
func (s *Server) usageRowsLocked(index int, rows []view.PlanQuota) func() {
	if rows == nil {
		return nil
	}
	items := make([]usageItem, len(rows))
	for i, row := range rows {
		items[i] = usageItem{
			usageSource: usageSource{InstanceID: row.InstanceID, Provider: row.Provider, Item: row.Item},
			Label:       usageLabel(row.Label, row.Item),
		}
	}
	group := &s.usageGroups[index]
	if slices.Equal(group.items, items) {
		return nil
	}
	group.items = items
	s.usage.parts[index].local = s.wantsUsageLocked(index)
	s.usage.updateLocked()
	return func() {
		s.rememberUsageItems()
		s.broadcast(proto.EventUsageSettingsChanged, struct{}{})
	}
}

func (s *Server) wantsUsageLocked(index int) bool {
	items := s.usageGroups[index].items
	return s.quotaOff != nil && (len(items) == 0 || slices.ContainsFunc(items, func(item usageItem) bool {
		return !s.quotaOff[item.usageSource]
	}))
}

// reloadMu precedes usage.mu. Publish an immutable filter to the pollers;
// they never take reloadMu while holding usage.mu.
func (s *Server) refreshQuota() {
	var off map[usageSource]bool
	if s.quotaAvailable && s.quotaEnabled {
		off = s.pluginUsage.filters()
	}
	s.usage.mu.Lock()
	defer s.usage.mu.Unlock()
	s.quotaOff = off
	for i := range s.usageGroups {
		s.usage.parts[i].local = s.wantsUsageLocked(i)
	}
	s.usage.updateLocked()
	s.projectQuotaLocked(s.usage.snapshot)
}

// Direct subscribers always receive the full snapshot. Reproject on a
// preference change even when there is no demand for another poll.
func (s *Server) projectQuotaLocked(rows []view.PlanQuota) {
	if s.quotaOff == nil && s.quotaFooter == nil {
		return
	}
	var visible []view.PlanQuota
	if s.quotaOff != nil {
		for _, row := range rows {
			if !s.quotaOff[usageSource{row.InstanceID, row.Provider, row.Item}] {
				visible = append(visible, row)
			}
		}
	}
	s.quotaFooter = quotaDisplay(visible)
	select {
	case s.quotaChanged <- struct{}{}:
	default:
	}
}

func (s *Server) quotaSnapshot() *view.QuotaFooter {
	if s.usage == nil {
		return nil
	}
	s.usage.mu.Lock()
	defer s.usage.mu.Unlock()
	return s.quotaFooter
}

// Coalesce bursts from independent providers without losing the last update.
// daemon.info and the event stream always expose the same published snapshot.
func (s *Server) watchQuotaFooter() {
	var cooldown <-chan time.Time
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.quotaChanged:
			if cooldown != nil {
				continue
			}
		case <-cooldown:
			cooldown = nil
		}

		footer := s.quotaSnapshot()
		s.mu.Lock()
		if !reflect.DeepEqual(s.info.QuotaFooter, footer) {
			s.info.QuotaFooter = footer
			s.broadcastLocked(event(proto.EventUsageFooterChanged, proto.UsageFooter{Footer: footer}))
			cooldown = time.After(200 * time.Millisecond)
		}
		s.mu.Unlock()
	}
}

type usageFeed[T any] struct {
	ctx      context.Context
	interval time.Duration
	name     string
	wrap     func([]T) any
	notify   func([]T)             // updates the presentation cache under mu; never calls Lua
	onRows   func(int, []T) func() // runs under mu, returns work to do after unlock

	mu       sync.Mutex
	peers    map[*peer]bool
	parts    []usagePart[T] // registry order, independent of response order
	snapshot []T
}

type usagePart[T any] struct {
	local  bool          // native quota display demand
	ready  chan struct{} // closed while at least one consumer is interested
	active context.Context
	cancel context.CancelFunc
	rows   []T
}

func newUsageFeed[T any](ctx context.Context, n int, name string, wrap func([]T) any, notify func([]T)) *usageFeed[T] {
	parts := make([]usagePart[T], n)
	for i := range parts {
		parts[i].ready = make(chan struct{})
	}
	return &usageFeed[T]{
		ctx: ctx, interval: usagePollInterval, name: name, wrap: wrap, notify: notify,
		peers: make(map[*peer]bool), parts: parts, snapshot: []T{},
	}
}

func (f *usageFeed[T]) subscribe(p *peer, id uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.peers[p] = true
	// Queue the snapshot under the publication lock, before any newer event.
	p.reply(id, f.wrap(f.snapshot), nil)
	f.updateLocked()
}

func (f *usageFeed[T]) leave(p *peer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.peers, p)
	f.updateLocked()
}

func (f *usageFeed[T]) updateLocked() {
	for i := range f.parts {
		part := &f.parts[i]
		want := part.local || len(f.peers) > 0
		if want && part.active == nil {
			part.active, part.cancel = context.WithCancel(f.ctx)
			close(part.ready)
		} else if !want && part.active != nil {
			part.cancel()
			part.active, part.cancel = nil, nil
			part.ready = make(chan struct{})
		}
	}
}

func (f *usageFeed[T]) poll(index int, read func(context.Context) []T) {
	// Keep the deadline across demand changes. Rapid tab switches must not
	// cause a burst of calls, even when a previous request was cancelled.
	var next time.Time
	for f.ctx.Err() == nil {
		f.mu.Lock()
		active, ready := f.parts[index].active, f.parts[index].ready
		f.mu.Unlock()
		if active == nil {
			select {
			case <-ready:
				continue
			case <-f.ctx.Done():
				return
			}
		}
		if wait := time.Until(next); wait > 0 {
			select {
			case <-time.After(wait):
			case <-active.Done():
				continue
			}
		}
		if active.Err() != nil {
			continue
		}
		next = time.Now().Add(f.interval)
		ctx, cancel := context.WithTimeout(active, 30*time.Second)
		rows := read(ctx)
		if ctx.Err() != nil {
			rows = nil
		}
		cancel()
		if after := f.publish(active, index, rows); after != nil {
			after()
		}
	}
}

func (f *usageFeed[T]) publish(active context.Context, index int, rows []T) func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if active.Err() != nil {
		return nil
	}
	// nil (failed) and empty (reported nothing) carry the same live values;
	// only onRows tells them apart, so neither emits a redundant change.
	prev := f.parts[index].rows
	if !reflect.DeepEqual(prev, rows) && (len(prev) != 0 || len(rows) != 0) {
		f.parts[index].rows = rows
		f.snapshot = []T{}
		for _, part := range f.parts {
			f.snapshot = append(f.snapshot, part.rows...)
		}
		if f.notify != nil {
			f.notify(f.snapshot)
		}
		if len(f.peers) != 0 {
			msg := event(f.name, f.wrap(f.snapshot))
			for p := range f.peers {
				p.send(msg)
			}
		}
	}
	if f.onRows != nil {
		return f.onRows(index, rows)
	}
	return nil
}
