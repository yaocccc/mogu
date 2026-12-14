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
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

var (
	usagePollInterval = time.Minute
	usageTransport    http.RoundTripper // Pi quota transport override for tests
)

// A group owns one request, not one settings row. Only a backend response
// can introduce items; the provider list alone says nothing about logins.
type usageGroup struct {
	instanceID, provider string
	reader               driver.UsageProvider
	items                []usageItem
}

type usageItem struct {
	plugin.UsageSource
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

// Startup only, before initUsage and before the server accepts requests.
// Bind saved items to registered groups before enabling even the first poll.
func (s *Server) restoreUsageItems(saved []usageItem) {
	s.savedUsage = slices.Clone(saved)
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
			group := usageGroup{instanceID: instance.ID, provider: provider, reader: p}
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
		func(rows []view.PlanQuota) any { return proto.UsagePlans{Plans: rows} }, s.plugins.setPlans)
	s.usage.onRows = s.usageRowsLocked
	s.accounts = newUsageFeed(s.ctx, len(instances), proto.EventAccountsChanged,
		func(rows []view.Account) any { return proto.Accounts{Accounts: rows} }, s.plugins.setAccounts)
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
	s.refreshPluginSubscriptions()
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
		rows = append(rows, view.PlanQuota{
			InstanceID: g.instanceID, Provider: v.Provider, Item: v.Item, Label: v.Label, Short: v.Short,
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
			UsageSource: plugin.UsageSource{InstanceID: row.InstanceID, Provider: row.Provider, Item: row.Item},
			Label:       usageLabel(row.Label, row.Item),
		}
	}
	group := &s.usageGroups[index]
	if slices.Equal(group.items, items) {
		return nil
	}
	group.items = items
	s.usage.parts[index].plugin = s.wantsUsageLocked(index)
	s.usage.updateLocked()
	return func() {
		s.rememberUsageItems()
		s.broadcast(proto.EventPluginsChanged, struct{}{})
	}
}

func (s *Server) wantsUsageLocked(index int) bool {
	group := &s.usageGroups[index]
	keys := make([]string, len(group.items))
	for i, item := range group.items {
		keys[i] = item.Item
	}
	return s.plugins.manager.WantsUsage(group.instanceID, group.provider, keys)
}

func (s *Server) refreshPluginSubscriptions() {
	s.usage.mu.Lock()
	for i := range s.usageGroups {
		s.usage.parts[i].plugin = s.wantsUsageLocked(i)
	}
	s.usage.updateLocked()
	s.usage.mu.Unlock()
	_, accounts := s.plugins.manager.Subscriptions()
	s.accounts.setPlugin(accounts)
}

type usageFeed[T any] struct {
	ctx      context.Context
	interval time.Duration
	name     string
	wrap     func([]T) any
	notify   func([]T)             // updates the plugin manager's cache; never calls Lua
	onRows   func(int, []T) func() // runs under mu, returns work to do after unlock

	mu       sync.Mutex
	peers    map[*peer]bool
	parts    []usagePart[T] // registry order, independent of response order
	snapshot []T
}

type usagePart[T any] struct {
	plugin bool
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

func (f *usageFeed[T]) setPlugin(enabled bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.parts {
		f.parts[i].plugin = enabled
	}
	f.updateLocked()
}

func (f *usageFeed[T]) updateLocked() {
	for i := range f.parts {
		part := &f.parts[i]
		want := part.plugin || len(f.peers) > 0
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
		f.notify(f.snapshot)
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
