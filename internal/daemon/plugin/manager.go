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
	Blocks          string // Immutable, validated display JSON. No Lua values or handlers.
}
type Widget struct {
	Kind, ID, Title, TitleZh string
	EmptyText                string
	CountRows                bool
}
type Result struct {
	Notify, Editor string
	Open           string // validated view JSON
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
	dir            string
	changed        func()
	summaryChanged func()

	// Serializes staging, replacement and durable writes. A retiring
	// worker can abandon a queued save on stop, before replace joins it.
	lifecycle    chan struct{}
	notices      notificationHost
	bindings     map[string]HostBinding // replaced with active under mu
	validateView ToolViewValidator
	publishViews func([]ToolView)
	mu           sync.RWMutex
	generation   uint64               // active VMs and their tool views, under mu
	genCancel    chan struct{}        // closed & replaced on generation advance or Close, under mu
	active       map[string]*instance // nil after Close
	failures     map[string]string    // sanitized load categories, replaced with active
}

type instance struct {
	*vm
	view snapshot // immutable snapshots, published under Manager.mu
	jobs chan job
	stop chan struct{}
	done chan struct{}
}

type job struct {
	event  string
	data   map[string]string
	notice *notice // only for an explicit payload subscription

	ctx              context.Context
	cardID, actionID string
	bindingID        string
	private          bool
	name             string
	args             string
	snapshot         map[string]any
	unavailable      string
	reply            chan response
	summary          chan []Summary // separate read-only reply; no snapshot publication
}

type response struct {
	result Result
	err    error
}

// New starts no workers. changed is a lightweight invalidation hook: it
// may inspect snapshots but must not block or manage plugin lifetimes.
func New(dir string, changed func()) *Manager {
	return &Manager{
		dir:       dir,
		changed:   changed,
		active:    make(map[string]*instance),
		genCancel: make(chan struct{}),
		lifecycle: make(chan struct{}, 1),
	}
}

// stage sets up a private VM. The worker starts only after publication.
func (m *Manager) stage(id string, config map[string]any) (*instance, error) {
	v, view, err := load(m.dir, id, config, m.validateView)
	if err != nil {
		return nil, err
	}
	p := &instance{vm: v, view: view, jobs: make(chan job, 32), stop: make(chan struct{}), done: make(chan struct{})}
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
				m.replace(m.active, nil, failures)
			}
			return err
		}
		// A revoked subscription must pass onLoad again, even when the
		// original configuration has since been restored.
		if reload || prev == nil || prev.groupHash != configHash(cfg[id]) ||
			(len(prev.payloads) != 0 && m.notices.ctx != nil && m.notices.current.Load().get(id) == nil) {
			staged, err = m.stage(id, cfg[id])
			if err != nil {
				if prev != nil || reload {
					failures[id] = loadProblem(err)
					revoke := prev != nil && prev.groupHash != configHash(cfg[id])
					m.replace(m.active, map[string]bool{id: revoke}, failures)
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
		changed = m.replace(next, nil, failures)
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
			staged, err := m.stage(id, cfg[id])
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
	changed := m.replace(next, revoke, failures)
	<-m.lifecycle
	if changed && m.changed != nil {
		m.changed()
	}
	return errors.Join(errs...)
}

func (m *Manager) Close() {
	m.lifecycle <- struct{}{}
	defer func() { <-m.lifecycle }()
	m.replace(nil, nil, nil)
}

// Publish the registry and its HTTP capability together, never waiting for
// Lua or the network under mu. Emitters must not bind a new target to an old VM.
func (m *Manager) replace(next map[string]*instance, revoke map[string]bool, failures map[string]string) bool {
	delivery := m.prepareNotifications(next, revoke)
	m.mu.Lock()
	before := m.snapshot()
	old := m.active
	m.bindings = hostBindings(old, next, m.bindings)
	if next == nil || !maps.Equal(old, next) {
		m.generation++
		if m.genCancel != nil {
			close(m.genCancel)
			m.genCancel = nil
		}
		if next != nil {
			m.genCancel = make(chan struct{})
		}
	}
	m.active = next
	m.failures = failures
	viewsChanged := m.replaceToolViews(old, next)
	previous := m.notices.current.Swap(delivery)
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
		cards: [cardAreas][]Card{dashboard: m.cards(dashboard), sidebar: m.cards(sidebar)},
	}
}

func (s snapshot) equal(other snapshot) bool {
	return slices.Equal(s.cards[dashboard], other.cards[dashboard]) &&
		slices.Equal(s.cards[sidebar], other.cards[sidebar])
}

// Cards returns the current Dashboard cards, sorted by qualified ID.
func (m *Manager) Cards() []Card {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cards(dashboard)
}

// Sidebar returns visible sidebar cards, sorted by qualified ID.
func (m *Manager) Sidebar() []Card {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cards(sidebar)
}

func (m *Manager) cards(area int) []Card {
	var cards []Card
	for _, p := range m.active {
		cards = append(cards, p.view.cards[area]...)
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

// SummaryStamp reads registrations at replacement, not at the later widget broadcast.
func (m *Manager) SummaryStamp() (generation uint64, registered bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, p := range m.active {
		if len(p.summaries) != 0 {
			return m.generation, true
		}
	}
	return m.generation, false
}

// WithRegistry fences a short nonblocking read or enqueue against replacement.
// fn must not call back into Manager.
func (m *Manager) WithRegistry(generation uint64, fn func()) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.generation != generation || m.active == nil {
		return false
	}
	fn()
	return true
}

// Widgets reads only metadata frozen in onLoad. A registration stays
// discoverable even while its renderer returns no rows.
func (m *Manager) Widgets() []Widget {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var widgets []Widget
	for _, p := range m.active {
		for _, r := range p.renderers[dashboard] {
			widgets = append(widgets, Widget{Kind: "card", ID: r.id, Title: r.title})
		}
		for _, r := range p.renderers[sidebar] {
			widgets = append(widgets, Widget{Kind: "sidebar", ID: r.id, Title: r.title})
		}
		for _, r := range p.summaries {
			widgets = append(widgets, Widget{Kind: "summary", ID: r.ID, Title: r.Title, EmptyText: r.emptyText, CountRows: r.countRows})
		}
	}
	slices.SortFunc(widgets, func(a, b Widget) int {
		return cmp.Or(strings.Compare(a.Kind, b.Kind), strings.Compare(a.ID, b.ID))
	})
	return widgets
}

func (m *Manager) Commands() []string {
	names, _ := m.Registry()
	return names
}

// Registry snapshots qualified commands and their current host activations together.
func (m *Manager) Registry() ([]string, map[string]HostBinding) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var names []string
	for id, p := range m.active {
		for name := range p.commands {
			names = append(names, id+"."+name)
		}
	}
	slices.Sort(names)
	return names, maps.Clone(m.bindings)
}

// emit only takes read-only event metadata, not prompts or results. The
// caller must not mutate data afterwards. A full queue drops the new event.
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
	return m.RunCommand(ctx, name, args, "", read)
}

// RunCommand checks host activations before any snapshot lookup. An ordinary
// slash command carries no binding and follows the same instance-pinned path.
func (m *Manager) RunCommand(ctx context.Context, name, args, bindingID string, read SnapshotReader) (Result, error) {
	id, local, ok := strings.Cut(name, ".")
	if !ok || !validID.MatchString(id) || !validCommand.MatchString(local) || !validText(args, 4096) {
		return Result{}, errors.New("invalid plugin command or arguments")
	}
	m.mu.RLock()
	p := m.active[id]
	b := m.bindings[contextHost]
	m.mu.RUnlock()
	if bindingID != "" && (b.ID != bindingID || b.Command != name || args != "") {
		return Result{}, errHostBinding
	}
	if p == nil || p.commands[local] == nil {
		return Result{}, errors.New("unknown plugin command")
	}
	j := job{ctx: ctx, name: local, args: args, bindingID: bindingID}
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

// loop is the sole VM owner after onLoad. Publish before replying, so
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
		}
		select {
		case <-p.stop:
			return
		default:
		}
		if j.ctx != nil && j.ctx.Err() != nil {
			continue
		}
		if j.summary != nil {
			j.summary <- p.renderSummaries(j)
			continue
		}
		result, view, err := p.runJob(m, j)
		publish := err == nil && !view.equal(p.view)
		invalidate := err == nil && m.summaryChanged != nil && p.hasSummaryRenderer()
		if publish || invalidate {
			m.mu.Lock()
			active := m.active[p.id] == p
			if active && publish {
				p.view = view
			}
			m.mu.Unlock()
			if active && invalidate {
				go m.summaryChanged()
			}
			if active && publish && m.changed != nil {
				m.changed()
			}
		}
		if j.reply != nil {
			j.reply <- response{result, err}
		}
	}
}

func (p *instance) runJob(m *Manager, j job) (Result, snapshot, error) {
	if j.actionID != "" {
		a, ok := p.view.action(j.cardID, j.actionID)
		if !ok {
			return Result{}, snapshot{}, errAction
		}
		j.name, j.args, j.private = a.handler, a.args, a.private
	}
	// An activation can lose ownership while reading a snapshot or waiting
	// in the queue, even when this VM survives. Serialize the final check
	// and the callback (including any save) with registry replacement.
	if j.bindingID != "" {
		if err := p.acquire(m, j.ctx); err != nil {
			return Result{}, snapshot{}, err
		}
		defer func() { <-m.lifecycle }()
		if m.active[p.id] != p || m.bindings[contextHost].ID != j.bindingID {
			return Result{}, snapshot{}, errHostBinding
		}
	}
	result, view, err := p.handle(j, p.view)
	if p.state.pending == nil {
		return result, view, err
	}
	defer func() { p.state.pending = nil }()
	if err != nil {
		return Result{}, snapshot{}, err
	}
	ctx := cmp.Or(j.ctx, context.Background())
	if j.bindingID == "" {
		if err := p.acquire(m, ctx); err != nil {
			return Result{}, snapshot{}, err
		}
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

func (p *instance) acquire(m *Manager, ctx context.Context) error {
	select {
	case <-p.stop:
		return errClosed
	case <-ctx.Done():
		return ctx.Err()
	case m.lifecycle <- struct{}{}:
		return nil
	}
}
