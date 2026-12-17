// Package plugin hosts explicitly enabled, trusted Lua plugins. A slow
// plugin can fill its own queue, but cannot block event producers or reads.
package plugin

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
)

type Card struct {
	ID, Title, Text string
	Spans           []Span
	Checklist       bool
	Actions         []Action
}
type Widget struct{ Kind, ID, Title, TitleZh string }
type Result struct {
	Notify, Editor string
	Panel          string // JSON object checked by the panel validator, or empty
}

var (
	// Plugin IDs may use lowerCamelCase; card names stay lowercase.
	validID   = regexp.MustCompile(`^[a-z][a-zA-Z0-9_-]{0,31}$`)
	validName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	// Command local names may use any letters or digits (e.g. Chinese), but
	// no spaces, dots, colons or slashes: clients split on those.
	validCommand = regexp.MustCompile(`^[\p{L}\p{N}_-]{1,32}$`)
	errClosed    = errors.New("plugin unavailable")
)

const maxEnabled = 16

var errTooManyPlugins = fmt.Errorf("at most %d plugins can be enabled", maxEnabled)

func ValidateIDs(ids []string) error {
	if len(ids) > maxEnabled {
		return errTooManyPlugins
	}
	for i, id := range ids {
		if !validID.MatchString(id) || slices.Contains(ids[:i], id) {
			return errors.New("invalid or duplicate plugin ID")
		}
	}
	return nil
}

type Manager struct {
	dir     string
	changed func()

	// Serializes staging, replacement and durable writes. A retiring
	// worker can abandon a queued save on stop, before replace joins it.
	lifecycle    chan struct{}
	notices      notificationHost
	panel        func(string) error // set before the first load, read by workers
	validateView ToolViewValidator
	publishViews func([]ToolView)
	mu           sync.RWMutex
	active       map[string]*instance  // nil after Close
	failures     map[string]string     // sanitized load categories, replaced with active
	backend      []BackendSubscription // effective declarations, replaced along with active
	inputs       inputs                // immutable, shared by all VM callbacks
}

type instance struct {
	*vm
	view    snapshot // immutable snapshots, published under Manager.mu
	jobs    chan job
	refresh chan struct{} // coalesced input changes, nil if not subscribed
	stop    chan struct{}
	done    chan struct{}
}

type job struct {
	event  string
	data   map[string]string
	notice *notice // only for an explicit payload subscription

	ctx              context.Context
	cardID, actionID string
	private          bool
	name             string
	args             string
	snapshot         map[string]any
	unavailable      string
	reply            chan response
}

type response struct {
	result Result
	err    error
}

// New starts no workers. changed is a lightweight invalidation hook: it
// may inspect snapshots but must not block or manage plugin lifetimes.
func New(dir string, changed func()) *Manager {
	return &Manager{dir: dir, changed: changed, active: make(map[string]*instance), lifecycle: make(chan struct{}, 1)}
}

// SetPanelValidator binds the host's panel rules before the first plugin load.
// A command with a rejected final panel fails without saving or publishing.
func (m *Manager) SetPanelValidator(validate func(string) error) {
	m.panel = validate
}

// stage sets up a private VM. The worker starts only after publication.
func (m *Manager) stage(id string, in inputs, config map[string]any) (*instance, error) {
	v, view, err := load(m.dir, id, in, config, m.validateView)
	if err != nil {
		return nil, err
	}
	view.bindActions(snapshot{})
	p := &instance{vm: v, view: view, jobs: make(chan job, 32), stop: make(chan struct{}), done: make(chan struct{})}
	if v.sources != 0 {
		p.refresh = make(chan struct{}, 1)
	}
	return p, nil
}

// SetEnabled changes a single plugin without resetting other VMs. The caller
// persists the validated ID list in commit, even for an already matching VM.
// commit runs under lifecycle (not mu) and must not manage plugin lifetimes.
func (m *Manager) SetEnabled(id string, enabled bool, commit func() error) error {
	return m.updateOne(id, enabled, false, commit)
}

// ReloadOne replaces just the selected VM, without editing the enabled list.
// The caller verifies that id is configured while holding the settings lock.
func (m *Manager) ReloadOne(id string) error {
	return m.updateOne(id, true, true, func() error { return nil })
}

func (m *Manager) updateOne(id string, enabled, reload bool, commit func() error) error {
	if err := ValidateIDs([]string{id}); err != nil {
		return err
	}
	m.lifecycle <- struct{}{}
	var changed bool
	defer func() {
		<-m.lifecycle
		if changed && m.changed != nil {
			m.changed()
		}
	}()
	if m.active == nil {
		return errClosed
	}
	prev := m.active[id]
	in := m.currentInputs()
	failures := maps.Clone(m.failures)
	if failures == nil {
		failures = make(map[string]string)
	}
	var staged *instance
	if enabled {
		if prev == nil && len(m.active) >= maxEnabled {
			return errTooManyPlugins
		}
		cfg, err := readConfig(m.dir)
		if err != nil {
			m.notices.current.Swap(nil).stopExcept(nil)
			if reload {
				failures[id] = loadProblem(err)
				m.replace(m.active, in, nil, failures)
			}
			return err
		}
		// A revoked subscription must pass setup again, even when the
		// original configuration has since been restored.
		if reload || prev == nil || prev.groupHash != configHash(cfg[id]) ||
			(len(prev.payloads) != 0 && m.notices.ctx != nil && m.notices.current.Load().get(id) == nil) {
			staged, err = m.stage(id, in, cfg[id])
			if err != nil {
				if prev != nil || reload {
					failures[id] = loadProblem(err)
					revoke := prev != nil && prev.groupHash != configHash(cfg[id])
					m.replace(m.active, in, map[string]bool{id: revoke}, failures)
				}
				return err
			}
		}
	}
	if commit == nil || commit() != nil {
		if staged != nil {
			staged.shutdown()
		}
		return errors.New("could not save plugin configuration")
	}
	if staged != nil || (!enabled && (prev != nil || failures[id] != "")) {
		next := maps.Clone(m.active)
		delete(failures, id)
		if enabled {
			next[id] = staged
		} else {
			delete(next, id)
		}
		changed = m.replace(next, in, nil, failures)
	}
	return nil
}

// Reload stages replacements before publishing them. A failed replacement
// keeps its previous VM; IDs omitted from the list are always unloaded.
func (m *Manager) Reload(ids []string) error {
	if err := ValidateIDs(ids); err != nil {
		return err
	}
	m.lifecycle <- struct{}{}
	if m.active == nil {
		<-m.lifecycle
		return errClosed
	}
	in := m.currentInputs()
	next := make(map[string]*instance, len(ids))
	failures := make(map[string]string)
	var errs []error
	revoke := make(map[string]bool)
	var cfg pluginConfig
	var configErr error
	if len(ids) > 0 {
		cfg, configErr = readConfig(m.dir)
		if configErr != nil {
			errs = append(errs, configErr)
		}
	}
	for _, id := range ids {
		// A bad snapshot retains only the requested VMs and no delivery.
		p := m.active[id]
		if configErr == nil {
			staged, err := m.stage(id, in, cfg[id])
			if err != nil {
				errs = append(errs, fmt.Errorf("plugin %s: %w", id, err))
				failures[id] = loadProblem(err)
			} else {
				p = staged
			}
		} else {
			failures[id] = loadProblem(configErr)
		}
		if p != nil {
			next[id] = p
			// Never send from a retained VM with obsolete credentials.
			if p == m.active[id] && (configErr != nil || p.groupHash != configHash(cfg[id])) {
				revoke[id] = true
			}
		}
	}
	changed := m.replace(next, in, revoke, failures)
	<-m.lifecycle
	if changed && m.changed != nil {
		m.changed()
	}
	return errors.Join(errs...)
}

func (m *Manager) Close() {
	m.lifecycle <- struct{}{}
	defer func() { <-m.lifecycle }()
	m.replace(nil, inputs{}, nil, nil)
}

// Publish the registry and its HTTP capability together, never waiting for
// Lua or the network under mu. Emitters must not bind a new target to an old VM.
func (m *Manager) replace(next map[string]*instance, staged inputs, revoke map[string]bool, failures map[string]string) bool {
	delivery := m.prepareNotifications(next, revoke)
	m.mu.Lock()
	before := m.snapshot()
	old := m.active
	m.active = next
	m.failures = failures
	m.backend = backendSubscriptions(next)
	viewsChanged := m.replaceToolViews(old, next)
	previous := m.notices.current.Swap(delivery)
	// An update during setup only woke the old VMs. Catch up the new
	// registry without waiting for the next provider poll.
	if !slices.Equal(m.inputs.plans, staged.plans) {
		m.signal(usageSource)
	}
	if !slices.Equal(m.inputs.accounts, staged.accounts) {
		m.signal(accountsSource)
	}
	if m.inputs.disabledGen != staged.disabledGen {
		m.signal(usageSource)
	}
	changed := viewsChanged || !before.equal(m.snapshot())
	m.mu.Unlock()
	previous.stopExcept(delivery)
	for id, p := range next {
		if old[id] != p {
			go p.loop(m)
		}
	}
	for id, p := range old {
		if next[id] != p {
			close(p.stop)
		}
	}
	for id, p := range old {
		if next[id] != p {
			<-p.done
		}
	}
	return changed
}

func (m *Manager) snapshot() snapshot {
	return snapshot{
		cards:     [cardAreas][]Card{dashboard: m.cards(dashboard), sidebar: m.cards(sidebar)},
		placement: m.planPlacement(),
		backend:   m.backend,
		footer:    m.footer(),
		meters:    m.meterCards(),
	}
}

func (s snapshot) equal(other snapshot) bool {
	return s.placement == other.placement && s.footer.equal(other.footer) &&
		slices.EqualFunc(s.backend, other.backend, BackendSubscription.Equal) &&
		slices.EqualFunc(s.meters, other.meters, MeterCard.equal) &&
		slices.EqualFunc(s.cards[dashboard], other.cards[dashboard], Card.equal) &&
		slices.EqualFunc(s.cards[sidebar], other.cards[sidebar], Card.equal)
}

// PlanPlacement returns the placement declared by the lexicographically
// first plugin ID with a placement, or "" when none does (clients then
// hide the plan).
func (m *Manager) PlanPlacement() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.planPlacement()
}

func (m *Manager) planPlacement() string {
	var first, placement string
	for id, p := range m.active {
		if p.view.placement != "" && (first == "" || id < first) {
			first, placement = id, p.view.placement
		}
	}
	return placement
}

// Cards returns the current Dashboard cards, sorted by qualified ID.
func (m *Manager) Cards() []Card {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cards(dashboard)
}

// DashboardSnapshot returns text and meter cards from the same publication.
func (m *Manager) DashboardSnapshot() ([]Card, []MeterCard) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	meters := m.meterCards()
	for i := range meters {
		meters[i].Meters = slices.Clone(meters[i].Meters)
		meters[i].Details = cloneDetails(meters[i].Details)
	}
	return m.cards(dashboard), meters
}

func (m *Manager) meterCards() []MeterCard {
	var cards []MeterCard
	for _, p := range m.active {
		cards = append(cards, p.view.meters...)
	}
	slices.SortFunc(cards, func(a, b MeterCard) int { return strings.Compare(a.ID, b.ID) })
	return cards
}

// Sidebar returns visible sidebar cards, sorted by qualified ID.
func (m *Manager) Sidebar() []Card {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cards(sidebar)
}

// SidebarSnapshot returns cards and the first visible footer from the
// same publication, so a full replacement cannot mix plugin generations.
func (m *Manager) SidebarSnapshot() ([]Card, Footer) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	f := m.footer()
	f.Meters = slices.Clone(f.Meters)
	f.Details = cloneDetails(f.Details)
	return m.cards(sidebar), f
}

func cloneDetails(details []FooterDetail) []FooterDetail {
	out := slices.Clone(details)
	for i := range out {
		out[i].Spans = slices.Clone(out[i].Spans)
	}
	return out
}

func (m *Manager) footer() Footer {
	var first string
	var footer Footer
	for id, p := range m.active {
		if p.view.footer.visible() && (first == "" || id < first) {
			first, footer = id, p.view.footer
		}
	}
	return footer
}

// Subscriptions reports the combined demand of the currently loaded VMs.
// Only a successful replacement changes an existing plugin's subscriptions.
func (m *Manager) Subscriptions() (usage, accounts bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var wanted sources
	for _, p := range m.active {
		wanted |= p.sources
	}
	return wanted&usageSource != 0, wanted&accountsSource != 0
}

// SetPlans never runs Lua or waits for a plugin's command/event queue.
// Each subscriber reads the latest snapshot when it handles the wakeup.
func (m *Manager) SetPlans(plans []Plan) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !slices.Equal(m.inputs.plans, plans) {
		m.inputs.plans = slices.Clone(plans)
		m.signal(usageSource)
	}
}

// SetDisabledUsage replaces the per-plugin usage filters, keyed by plugin ID.
// It keeps a private copy and wakes the affected usage subscribers, even when
// the plan snapshot itself is unchanged.
func (m *Manager) SetDisabledUsage(disabled map[string][]UsageSource) {
	next := make(map[string]map[UsageSource]struct{}, len(disabled))
	for id, list := range disabled {
		if len(list) == 0 {
			continue
		}
		set := make(map[UsageSource]struct{}, len(list))
		for _, s := range list {
			set[s] = struct{}{}
		}
		next[id] = set
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	prev := m.inputs.disabled
	m.inputs.disabled = next
	m.inputs.disabledGen++
	for id, p := range m.active {
		if p.sources&usageSource == 0 || maps.Equal(prev[id], next[id]) {
			continue
		}
		select {
		case p.refresh <- struct{}{}:
		default:
		}
	}
}

// WantsUsage reports whether any usage-subscribed plugin still shows at least
// one of items for the provider group. With no items, any subscriber counts.
func (m *Manager) WantsUsage(instanceID, provider string, items []string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for id, p := range m.active {
		if p.sources&usageSource == 0 {
			continue
		}
		if len(items) == 0 {
			return true
		}
		set := m.inputs.disabled[id]
		for _, item := range items {
			if _, off := set[UsageSource{instanceID, provider, item}]; !off {
				return true
			}
		}
	}
	return false
}

// SetAccounts replaces only the account metadata, independent of usage.
func (m *Manager) SetAccounts(accounts []Account) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !slices.Equal(m.inputs.accounts, accounts) {
		m.inputs.accounts = slices.Clone(accounts)
		m.signal(accountsSource)
	}
}

func (m *Manager) signal(source sources) {
	for _, p := range m.active {
		if p.sources&source == 0 {
			continue
		}
		select {
		case p.refresh <- struct{}{}:
		default:
		}
	}
}

func (m *Manager) currentInputs() inputs {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.inputs
}

func (m *Manager) cards(area int) []Card {
	var cards []Card
	for _, p := range m.active {
		for _, c := range p.view.cards[area] {
			c.Spans = slices.Clone(c.Spans)
			c.Actions = slices.Clone(c.Actions)
			for i := range c.Actions {
				c.Actions[i].Spans = slices.Clone(c.Actions[i].Spans)
			}
			cards = append(cards, c)
		}
	}
	slices.SortFunc(cards, func(a, b Card) int { return strings.Compare(a.ID, b.ID) })
	return cards
}

// IDs includes active plugins with no commands or visible cards.
func (m *Manager) IDs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]string, 0, len(m.active))
	for id := range m.active {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// Widgets reads only metadata frozen in setup. A registration stays
// discoverable even while its renderer returns no rows.
func (m *Manager) Widgets() []Widget {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var widgets []Widget
	for id, p := range m.active {
		for _, r := range p.renderers[dashboard] {
			widgets = append(widgets, Widget{Kind: "card", ID: r.id, Title: r.title})
		}
		if r := p.meters[dashboard]; r != nil {
			widgets = append(widgets, Widget{Kind: "meter", ID: id, Title: r.title, TitleZh: r.titleZh})
		}
		for _, r := range p.renderers[sidebar] {
			widgets = append(widgets, Widget{Kind: "sidebar", ID: r.id, Title: r.title})
		}
	}
	slices.SortFunc(widgets, func(a, b Widget) int {
		return cmp.Or(strings.Compare(a.Kind, b.Kind), strings.Compare(a.ID, b.ID))
	})
	return widgets
}

func (m *Manager) Commands() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var names []string
	for id, p := range m.active {
		for name := range p.commands {
			names = append(names, id+"."+name)
		}
	}
	slices.Sort(names)
	return names
}

// Emit only takes read-only event metadata, not prompts or results. The
// caller must not mutate data afterwards. A full queue drops the new event.
func (m *Manager) Emit(event string, data map[string]string) {
	m.emit(event, data, nil)
}

func (m *Manager) emit(event string, data map[string]string, n *notice) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for id, p := range m.active {
		if p.events[event] == nil {
			continue
		}
		j := job{event: event, data: data}
		if n != nil && p.payloads[event] && n.delivery(id, event) != nil {
			j.notice = n
		}
		select {
		case p.jobs <- j:
		default:
		}
	}
}

func (m *Manager) Run(ctx context.Context, name, args string) (Result, error) {
	return m.RunWithSnapshot(ctx, name, args, nil)
}

// SnapshotSource is selected by command registration, never by plugin ID.
type SnapshotSource uint8

const (
	SnapshotExtension SnapshotSource = iota + 1
	SnapshotSession
	// SnapshotContext is a separate opt-in for session stats that may include
	// sanitized native tool descriptions; SnapshotSession stays numbers-only.
	SnapshotContext
)

type SnapshotReader func(context.Context, string, SnapshotSource) (json.RawMessage, string)

// RunWithSnapshot reads a host-projected object only for an opted-in command.
// The reader runs synchronously under the caller's deadline, outside manager
// locks and the VM. Keep the selected instance even if a reload races the read.
func (m *Manager) RunWithSnapshot(ctx context.Context, name, args string, read SnapshotReader) (Result, error) {
	id, local, ok := strings.Cut(name, ".")
	if !ok || !validID.MatchString(id) || !validCommand.MatchString(local) || !validText(args, 4096) {
		return Result{}, errors.New("invalid plugin command or arguments")
	}
	m.mu.RLock()
	p := m.active[id]
	m.mu.RUnlock()
	if p == nil || p.commands[local] == nil {
		return Result{}, errors.New("unknown plugin command")
	}
	j := job{ctx: ctx, name: local, args: args}
	if source, ok := p.snapshots[local]; ok {
		j.unavailable = "no_session"
		if read != nil {
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
			raw, code := read(ctx, id, source)
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
			j.snapshot, j.unavailable = commandSnapshot(raw, code)
		}
	}
	return p.submit(j)
}

func commandSnapshot(raw json.RawMessage, code string) (map[string]any, string) {
	switch code {
	case "no_session", "not_live", "unsupported", "unavailable":
		return nil, code
	case "":
		if len(raw) <= 128<<10 {
			if obj := decodeJSONObject(raw, 16); obj != nil {
				return obj, ""
			}
		}
	}
	return nil, "unavailable"
}

func (p *instance) submit(j job) (Result, error) {
	if err := j.ctx.Err(); err != nil {
		return Result{}, err
	}
	j.reply = make(chan response, 1)
	select {
	case p.jobs <- j:
	default:
		return Result{}, errors.New("plugin busy")
	}
	select {
	case r := <-j.reply:
		return r.result, r.err
	case <-p.stop:
		return Result{}, errClosed
	case <-j.ctx.Done():
		return Result{}, j.ctx.Err()
	}
}

// loop is the sole VM owner after setup. Publish before replying, so
// a subsequent read observes the effects of the completed command.
func (p *instance) loop(m *Manager) {
	defer close(p.done)
	defer p.shutdown()
	for {
		var j job
		select {
		case <-p.stop:
			return
		case j = <-p.jobs:
		case <-p.refresh: // render only
		}
		select {
		case <-p.stop:
			return
		default:
		}
		if j.ctx != nil && j.ctx.Err() != nil {
			continue
		}
		var in inputs
		if p.sources != 0 {
			in = m.currentInputs()
		}
		result, view, err := p.runJob(m, j, in)
		view.bindActions(p.view)
		if err == nil && !view.equal(p.view) {
			m.mu.Lock()
			active := m.active[p.id] == p
			if active {
				p.view = view
			}
			m.mu.Unlock()
			if active && m.changed != nil {
				m.changed()
			}
		}
		if j.reply != nil {
			j.reply <- response{result, err}
		}
	}
}

func (p *instance) runJob(m *Manager, j job, in inputs) (Result, snapshot, error) {
	if j.actionID != "" {
		a, ok := p.view.action(j.cardID, j.actionID)
		if !ok {
			return Result{}, snapshot{}, errAction
		}
		j.name, j.args, j.private = a.handler, a.args, a.private
	}
	result, view, err := p.handle(j, in)
	if err == nil && result.Panel != "" && m.panel != nil {
		err = m.panel(result.Panel)
	}
	if err != nil {
		result, view = Result{}, snapshot{}
	}
	if p.state.pending == nil {
		return result, view, err
	}
	defer func() { p.state.pending = nil }()
	if err != nil {
		return Result{}, snapshot{}, err
	}
	ctx := cmp.Or(j.ctx, context.Background())
	select {
	case <-p.stop:
		return Result{}, snapshot{}, errClosed
	case <-ctx.Done():
		return Result{}, snapshot{}, ctx.Err()
	case m.lifecycle <- struct{}{}:
		defer func() { <-m.lifecycle }()
	}
	if m.active[p.id] != p {
		return Result{}, snapshot{}, errClosed
	}
	if err := p.state.commit(ctx); err != nil {
		return Result{}, snapshot{}, err
	}
	return result, view, nil
}
