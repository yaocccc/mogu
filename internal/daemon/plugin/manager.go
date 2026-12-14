// Package plugin hosts explicitly enabled, trusted Lua plugins. A slow
// plugin can fill its own queue, but cannot block event producers or reads.
package plugin

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
)

type Card struct{ ID, Title, Text string }
type Result struct{ Notify, Editor string }

var (
	validName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	// Command local names may use any letters or digits (e.g. Chinese), but
	// no spaces, dots, colons or slashes: clients split on those.
	validCommand = regexp.MustCompile(`^[\p{L}\p{N}_-]{1,32}$`)
	errClosed    = errors.New("plugin unavailable")
)

func ValidateIDs(ids []string) error {
	if len(ids) > 16 {
		return errors.New("at most 16 plugins can be enabled")
	}
	for i, id := range ids {
		if !validName.MatchString(id) || slices.Contains(ids[:i], id) {
			return errors.New("invalid or duplicate plugin ID")
		}
	}
	return nil
}

type Manager struct {
	dir     string
	changed func()

	lifecycle sync.Mutex // serialize reloads and shutdown, never taken by producers
	mu        sync.RWMutex
	active    map[string]*instance // nil after Close
}

type instance struct {
	*vm
	view snapshot // immutable snapshots, published under Manager.mu
	jobs chan job
	stop chan struct{}
	done chan struct{}
}

type job struct {
	event string
	data  map[string]string

	ctx   context.Context
	name  string
	args  string
	reply chan response
}

type response struct {
	result Result
	err    error
}

// New starts no workers. changed is a lightweight invalidation hook: it
// may inspect snapshots but must not block or manage plugin lifetimes.
func New(dir string, changed func()) *Manager {
	return &Manager{dir: dir, changed: changed, active: make(map[string]*instance)}
}

// Reload stages replacements before publishing them. A failed replacement
// keeps its previous VM; IDs omitted from the list are always unloaded.
func (m *Manager) Reload(ids []string) error {
	if err := ValidateIDs(ids); err != nil {
		return err
	}
	m.lifecycle.Lock()
	if m.active == nil {
		m.lifecycle.Unlock()
		return errClosed
	}
	next := make(map[string]*instance, len(ids))
	var errs []error
	for _, id := range ids {
		v, view, err := load(m.dir, id)
		if err != nil {
			errs = append(errs, fmt.Errorf("plugin %s: %w", id, err))
			if p := m.active[id]; p != nil {
				next[id] = p
			}
			continue
		}
		next[id] = &instance{v, view, make(chan job, 32), make(chan struct{}), make(chan struct{})}
	}
	changed := m.replace(next)
	m.lifecycle.Unlock()
	if changed && m.changed != nil {
		m.changed()
	}
	return errors.Join(errs...)
}

func (m *Manager) Close() {
	m.lifecycle.Lock()
	defer m.lifecycle.Unlock()
	m.replace(nil)
}

// replace swaps immutable registries, never waiting for Lua under mu.
func (m *Manager) replace(next map[string]*instance) bool {
	m.mu.Lock()
	before := m.snapshot()
	old := m.active
	m.active = next
	changed := !before.equal(m.snapshot())
	m.mu.Unlock()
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
	}
}

func (s snapshot) equal(other snapshot) bool {
	return s.placement == other.placement && slices.Equal(s.cards[dashboard], other.cards[dashboard]) &&
		slices.Equal(s.cards[sidebar], other.cards[sidebar])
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
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, p := range m.active {
		if p.events[event] != nil {
			select {
			case p.jobs <- job{event: event, data: data}:
			default:
			}
		}
	}
}

func (m *Manager) Run(ctx context.Context, name, args string) (Result, error) {
	id, local, ok := strings.Cut(name, ".")
	if !ok || !validName.MatchString(id) || !validCommand.MatchString(local) || !validText(args, 4096) {
		return Result{}, errors.New("invalid plugin command or arguments")
	}
	m.mu.RLock()
	p := m.active[id]
	m.mu.RUnlock()
	if p == nil || p.commands[local] == nil {
		return Result{}, errors.New("unknown plugin command")
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	reply := make(chan response, 1)
	select {
	case p.jobs <- job{ctx: ctx, name: local, args: args, reply: reply}:
	default:
		return Result{}, errors.New("plugin busy")
	}
	select {
	case r := <-reply:
		return r.result, r.err
	case <-p.stop:
		return Result{}, errClosed
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
}

// loop is the sole VM owner after setup. Publish before replying, so
// a subsequent read observes the effects of the completed command.
func (p *instance) loop(m *Manager) {
	defer close(p.done)
	defer p.shutdown()
	for {
		select {
		case <-p.stop:
			return
		case j := <-p.jobs:
			select {
			case <-p.stop:
				return
			default:
			}
			if j.ctx != nil && j.ctx.Err() != nil {
				continue
			}
			result, view, err := p.handle(j)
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
}
