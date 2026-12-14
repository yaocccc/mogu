package plugin

import (
	"maps"
	"regexp"
	"slices"

	lua "github.com/yuin/gopher-lua"
)

// BackendSubscription declares a public state stream for client rendering.
// Neither the state nor the backend RPC is exposed to Lua.
type BackendSubscription struct{ Driver, Key, Renderer string }

const maxBackendSubscriptions = 8

var backendName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]{0,63}$`)

func (v *vm) subscribeBackend(L *lua.LState) int {
	if !v.registering || L.GetTop() != 1 || len(v.backend) >= maxBackendSubscriptions {
		L.RaiseError("invalid backend subscription")
	}
	spec := L.CheckTable(1)
	spec.ForEach(func(k, _ lua.LValue) {
		switch k {
		case lua.LString("driver"), lua.LString("key"), lua.LString("renderer"):
		default:
			L.RaiseError("unknown backend subscription field")
		}
	})
	driver, _ := spec.RawGetString("driver").(lua.LString)
	key, _ := spec.RawGetString("key").(lua.LString)
	renderer, _ := spec.RawGetString("renderer").(lua.LString)
	if driver != "pi" || !backendName.MatchString(string(key)) || !backendName.MatchString(string(renderer)) {
		L.RaiseError("invalid backend subscription")
	}
	sub := BackendSubscription{string(driver), string(key), string(renderer)}
	for _, old := range v.backend {
		if old.Driver == sub.Driver && old.Key == sub.Key {
			L.RaiseError("duplicate backend subscription")
		}
	}
	v.backend = append(v.backend, sub)
	return 0
}

// Resolve conflicts once per registry change. Plugin ID, then declaration
// order, decides who owns a key and which streams fit the per-driver budget.
func backendSubscriptions(active map[string]*instance) []BackendSubscription {
	var out []BackendSubscription
	seen := make(map[string]map[string]bool)
	for _, id := range slices.Sorted(maps.Keys(active)) {
		for _, sub := range active[id].backend {
			keys := seen[sub.Driver]
			if keys == nil {
				keys = make(map[string]bool)
				seen[sub.Driver] = keys
			}
			if keys[sub.Key] || len(keys) >= maxBackendSubscriptions {
				continue
			}
			keys[sub.Key] = true
			out = append(out, sub)
		}
	}
	return out
}

// BackendSubscriptions returns an independent, ordered snapshot of the
// effective declarations of successfully loaded, enabled plugins.
func (m *Manager) BackendSubscriptions() []BackendSubscription {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.backend)
}
