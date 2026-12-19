package plugin

import (
	"slices"

	lua "github.com/yuin/gopher-lua"
)

const maxToolViews = 16

// ToolView is an immutable host-validated declaration. The VM only needs
// its kind, public driver:tool keys and RPC method, never the evaluator or tool data.
type ToolView interface {
	Kind() string
	Keys() []string
	SubsessionRPC() string
}

type ToolViewValidator func(id, kind string, raw []byte) (ToolView, error)

// SetToolViewHost binds the compiler and registry before the first load.
// publish runs under the registry lock and must not call back into Manager.
func (m *Manager) SetToolViewHost(validate ToolViewValidator, publish func([]ToolView)) {
	m.validateView, m.publishViews = validate, publish
}

// Freeze the whole graph now, including optional and unused branches.
func (v *vm) compileToolView(kind string, table *lua.LTable, validate ToolViewValidator) ToolView {
	raw, err := encodePostJSON(table)
	if err != nil || validate == nil {
		v.L.RaiseError("invalid tool view table")
	}
	view, err := validate(v.id, kind, raw)
	if err != nil || view == nil || view.Kind() != kind {
		v.L.RaiseError("invalid tool view")
	}
	for _, key := range view.Keys() {
		if !slices.Contains(v.meta.ToolViews, key) {
			v.meta.ToolViews = append(v.meta.ToolViews, key)
		}
	}
	return view
}

func (v *vm) registerToolView(kind string, validate ToolViewValidator) lua.LGFunction {
	return func(L *lua.LState) int {
		if !v.registering || validate == nil || L.GetTop() != 1 || len(v.toolViews) >= maxToolViews {
			L.RaiseError("invalid tool view registration")
		}
		// The admin switch skips declarations without failing the plugin's other features.
		table := L.CheckTable(1)
		if v.noToolViews {
			return 0
		}
		view := v.compileToolView(kind, table, validate)
		keys := view.Keys()
		for _, prev := range v.toolViews {
			if prev.Kind() != kind {
				continue
			}
			for _, key := range prev.Keys() {
				if slices.Contains(keys, key) {
					L.RaiseError("duplicate tool view")
				}
			}
		}
		if rpc := view.SubsessionRPC(); rpc != "" && !slices.Contains(v.meta.ToolViewRPCs, rpc) {
			v.meta.ToolViewRPCs = append(v.meta.ToolViewRPCs, rpc)
		}
		v.toolViews = append(v.toolViews, view)
		return 0
	}
}

// Keep the registry identity on failed staging and unrelated plugin updates.
// The host resolves collisions across plugins independently for each key.
func (m *Manager) replaceToolViews(old, next map[string]*instance) bool {
	if m.publishViews == nil {
		return false
	}
	changed := false
	for id, p := range old {
		if len(p.toolViews) != 0 && next[id] != p {
			changed = true
		}
	}
	var views []ToolView
	for id, p := range next {
		if len(p.toolViews) != 0 && old[id] != p {
			changed = true
		}
		views = append(views, p.toolViews...)
	}
	if changed {
		m.publishViews(views)
	}
	return changed
}
