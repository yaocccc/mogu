package catalog

import "sync"

// Model directory probes share the registry lifetime of this scanner, but not
// its session-discovery slots. A broken adapter cannot accumulate unbounded
// concurrent lookups or exhaust another instance's quota.
type modelDirectory struct {
	mu     sync.Mutex
	active map[string]int
	owners map[string]string
}

func (s *Scanner) BeginModelProbe(instance string) (release func(), ok bool) {
	d := &s.models
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.active == nil {
		d.active = make(map[string]int)
	}
	if d.active[instance] >= 8 {
		return nil, false
	}
	d.active[instance]++
	return func() { d.mu.Lock(); d.active[instance]--; d.mu.Unlock() }, true
}

// Only cache opaque ID -> instance hints, never an authorization to write.
// Eviction or a restart requires rediscovery, not fallback to another route.
func (s *Scanner) RememberRoutes(instance string, ids []string) {
	d := &s.models
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.owners == nil || len(d.owners)+len(ids) > 65536 {
		d.owners = make(map[string]string)
	}
	for _, id := range ids {
		if len(d.owners) >= 65536 {
			break
		}
		d.owners[id] = instance
	}
}

func (s *Scanner) RouteInstance(id string) string {
	d := &s.models
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.owners[id]
}
