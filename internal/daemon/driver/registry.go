package driver

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

var (
	ErrUnknownInstance     = errors.New("unknown backend instance")
	ErrUnavailable         = errors.New("backend unavailable for execution")
	ErrSettingsUnconfirmed = errors.New("settings unconfirmed")
	// ErrUnconfirmedExit means the writer was reaped, but storage is
	// untrusted. Resource reclamation alone cannot authorize mutation.
	ErrUnconfirmedExit = fmt.Errorf("%w", ErrUnavailable)
)

type Health uint8

const (
	UnknownHealth Health = iota
	Ready
	Unavailable
)

// Capabilities describes an instance ceiling, not a promise that every model
// or binding can perform an operation. An unreported feature is unsupported.
type Capabilities struct {
	SetModel, SetThinking, Images, Steer, FollowUp, Dequeue bool
	Approval, Compact, CompactInstructions, Fork, Commands  bool
	Extensions, InjectContext, WorkerTranscript, LiveRename bool
	// Commands and compaction on saved history require a verified selection.
	RequireAppliedSelection bool
	SharedSpeed             bool // instance-wide default in addition to turn overrides
	// An in-place command allows ordered pipelining; only native events
	// (not a reservation) indicate compaction progress.
	CompactInPlace bool
}

// Instance identifies a configured adapter, not a native store or a model.
// Label and model names need not be unique. An unavailable instance may still
// expose safe read-only metadata. HealthReason must be safe to display.
type Instance struct {
	ID, Kind, Label string
	Capabilities    Capabilities
	Health          Health
	HealthReason    string
	Driver          Driver
}

// Registry has static membership in configuration order. The assembly layer
// supplies enabled instances; registration never probes or launches a backend.
type Registry struct {
	mu      sync.RWMutex
	entries []Instance
	byID    map[string]int
}

func NewRegistry(enabled ...Instance) (*Registry, error) {
	r := &Registry{entries: slices.Clone(enabled), byID: make(map[string]int, len(enabled))}
	for n, i := range r.entries {
		if strings.TrimSpace(i.ID) == "" || strings.TrimSpace(i.Kind) == "" {
			return nil, errors.New("backend instance requires ID and kind")
		}
		if _, ok := r.byID[i.ID]; ok {
			return nil, fmt.Errorf("duplicate backend instance %q", i.ID)
		}
		if err := checkHealth(i, i.Health); err != nil {
			return nil, err
		}
		r.byID[i.ID] = n
	}
	return r, nil
}

func checkHealth(i Instance, h Health) error {
	if h > Unavailable || h == Ready && i.Driver == nil {
		return fmt.Errorf("invalid backend health for %q", i.ID)
	}
	return nil
}

func (r *Registry) SetHealth(id string, health Health, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	n, ok := r.byID[id]
	if !ok {
		return ErrUnknownInstance
	}
	if err := checkHealth(r.entries[n], health); err != nil {
		return err
	}
	r.entries[n].Health, r.entries[n].HealthReason = health, reason
	return nil
}

func (r *Registry) Instances() []Instance {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.entries)
}

func (r *Registry) Lookup(id string) (Instance, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if n, ok := r.byID[id]; ok {
		return r.entries[n], true
	}
	return Instance{}, false
}

// Writer resolves a specific instance for an execution attempt, without
// falling back to another instance or acquiring any native resources.
func (r *Registry) Writer(id string) (Instance, error) {
	i, ok := r.Lookup(id)
	if !ok {
		return Instance{}, ErrUnknownInstance
	}
	if i.Health != Ready {
		return Instance{}, ErrUnavailable
	}
	return i, nil
}
