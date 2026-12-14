package plugin

import (
	"maps"
	"regexp"
	"slices"

	lua "github.com/yuin/gopher-lua"
)

// BackendSubscription declares a public state stream for client rendering.
// Neither the state nor the backend RPC is exposed to Lua.
type BackendSubscription struct {
	Driver, Key, Renderer string
	// Empty Tool selects the default extension_state RPC source.
	Tool   string
	Fields map[string]string
}

func (s BackendSubscription) Equal(other BackendSubscription) bool {
	return s.Driver == other.Driver && s.Key == other.Key && s.Renderer == other.Renderer &&
		s.Tool == other.Tool && maps.Equal(s.Fields, other.Fields)
}

const maxBackendSubscriptions = 8

var backendName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]{0,63}$`)

// Only exact object lookups under details; no wildcards, array indexing or
// access to arguments, transcript text or arbitrary RPCs.
var detailPath = regexp.MustCompile(`^details(\.[a-zA-Z_][a-zA-Z0-9_-]{0,63}){1,8}$`)

func (v *vm) subscribeBackend(L *lua.LState) int {
	if !v.registering || L.GetTop() != 1 || len(v.backend) >= maxBackendSubscriptions {
		L.RaiseError("invalid backend subscription")
	}
	spec := L.CheckTable(1)
	spec.ForEach(func(k, _ lua.LValue) {
		switch k {
		case lua.LString("driver"), lua.LString("key"), lua.LString("renderer"),
			lua.LString("source"), lua.LString("tool"), lua.LString("fields"):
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
	sub := BackendSubscription{Driver: string(driver), Key: string(key), Renderer: string(renderer)}
	tool, fields := spec.RawGetString("tool"), spec.RawGetString("fields")
	switch spec.RawGetString("source") {
	case lua.LNil, lua.LString("extension_state"):
		if tool != lua.LNil || fields != lua.LNil {
			L.RaiseError("tool and fields require source=tool_result")
		}
	case lua.LString("tool_result"):
		name, _ := tool.(lua.LString)
		mapping, ok := fields.(*lua.LTable)
		if !backendName.MatchString(string(name)) || !ok {
			L.RaiseError("tool_result requires a tool name and fields")
		}
		sub.Tool = string(name)
		sub.Fields = make(map[string]string)
		mapping.ForEach(func(k, v lua.LValue) {
			field, _ := k.(lua.LString)
			path, _ := v.(lua.LString)
			if len(sub.Fields) >= 8 || !backendName.MatchString(string(field)) || !detailPath.MatchString(string(path)) {
				L.RaiseError("invalid tool_result field mapping")
			}
			sub.Fields[string(field)] = string(path)
		})
		if len(sub.Fields) == 0 {
			L.RaiseError("tool_result requires at least one field")
		}
	default:
		L.RaiseError("unknown backend subscription source")
	}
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
	out := slices.Clone(m.backend)
	for i := range out {
		out[i].Fields = maps.Clone(out[i].Fields)
	}
	return out
}
