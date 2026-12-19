package plugin

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	lua "github.com/yuin/gopher-lua"
)

const (
	dashboard = iota
	sidebar
	cardAreas
)

// All contributions are rendered and published together under one budget.
type snapshot struct {
	cards    [cardAreas][]Card
	bindings map[actionKey]string
}

type renderer struct {
	id, title string
	fn        *lua.LFunction
}

func validText(s string, limit int) bool {
	if len(s) > limit || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return false
		}
	}
	return true
}

func (v *vm) api(validateView ToolViewValidator) *lua.LTable {
	L := v.L
	api := L.NewTable()
	api.RawSetString("dashboard", v.cardAPI(dashboard))
	api.RawSetString("sidebar", v.cardAPI(sidebar))
	tools := L.NewTable()
	tools.RawSetString("register", L.NewFunction(v.registerToolView("card", validateView)))
	tools.RawSetString("usage", L.NewFunction(v.registerToolView("usage", validateView)))
	tools.RawSetString("transcript", L.NewFunction(v.registerToolView("transcript", validateView)))
	// As with ctx:panel, removed methods stay nil for capability checks.
	meta := L.NewTable()
	meta.RawSetString("__index", L.NewFunction(func(L *lua.LState) int {
		if L.Get(2) == lua.LString("view") {
			v.badToolView = true
		}
		return 0
	}))
	L.SetMetatable(tools, meta)
	api.RawSetString("tools", tools)
	api.RawSetString("on", L.NewFunction(func(L *lua.LState) int {
		name := L.CheckString(1)
		if !validEvent(name) {
			L.RaiseError("unknown event")
		}
		if !v.registering || v.events[name] != nil || L.GetTop() > 3 {
			L.RaiseError("invalid event registration")
		}
		if L.GetTop() == 3 {
			opts := L.CheckTable(3)
			opts.ForEach(func(key, value lua.LValue) {
				payload, ok := value.(lua.LBool)
				if key != lua.LString("payload") || !ok {
					L.RaiseError("invalid event options")
				}
				if payload {
					v.payloads[name] = true
				}
			})
		}
		v.events[name] = L.CheckFunction(2)
		return 0
	}))
	api.RawSetString("config", v.config)
	api.RawSetString("state", v.stateAPI())
	http := L.NewTable()
	http.RawSetString("post", L.NewFunction(v.httpPost))
	api.RawSetString("http", http)
	api.RawSetString("bind", L.NewFunction(v.registerBinding))
	api.RawSetString("command", L.NewFunction(v.registerHandler(v.commands, v.snapshots)))
	api.RawSetString("action", L.NewFunction(v.registerHandler(v.actions, nil)))
	return api
}

func (v *vm) registerHandler(handlers map[string]*lua.LFunction, snapshots map[string]SnapshotSource) lua.LGFunction {
	return func(L *lua.LState) int {
		name := L.CheckString(1)
		if !v.registering || !validCommand.MatchString(name) || handlers[name] != nil || len(handlers) >= 16 {
			L.RaiseError("invalid handler registration")
		}
		if L.GetTop() > 2 {
			if snapshots == nil || L.GetTop() != 3 {
				L.RaiseError("invalid handler options")
			}
			L.CheckTable(3).ForEach(func(key, value lua.LValue) {
				if key != lua.LString("snapshot") {
					L.RaiseError("invalid command options")
				}
				switch value {
				case lua.LFalse:
				case lua.LTrue:
					snapshots[name] = SnapshotExtension
				case lua.LString("session"):
					snapshots[name] = SnapshotSession
				case lua.LString("context"):
					snapshots[name] = SnapshotContext
				default:
					L.RaiseError("invalid command options")
				}
			})
		}
		handlers[name] = L.CheckFunction(2)
		return 0
	}
}

func (v *vm) cardAPI(area int) *lua.LTable {
	L := v.L
	api := L.NewTable()
	maxCards, maxTitle := 8, 128
	if area == sidebar {
		maxCards, maxTitle = 2, 64
	}
	api.RawSetString("register", L.NewFunction(func(L *lua.LState) int {
		name := L.CheckString(1)
		spec := L.CheckTable(2)
		title, _ := spec.RawGetString("title").(lua.LString)
		fn, _ := spec.RawGetString("render").(*lua.LFunction)
		if !v.registering || !validName.MatchString(name) || len(v.renderers[area]) >= maxCards ||
			title == "" || !validText(string(title), maxTitle) || fn == nil ||
			(area == sidebar && strings.ContainsAny(string(title), "\n\t")) {
			L.RaiseError("invalid card registration")
		}
		id := v.id + "." + name
		for _, r := range v.renderers[area] {
			if r.id == id {
				L.RaiseError("duplicate card")
			}
		}
		v.renderers[area] = append(v.renderers[area], renderer{id, string(title), fn})
		return 0
	}))
	return api
}

func (v *vm) callCommand(fn *lua.LFunction, j job, result *Result) error {
	L := v.L
	ctx := L.NewTable()
	ctx.RawSetString("args", lua.LString(j.args))
	// A plugin can retain the context or a bound method. Invalidate all
	// result setters before rendering, including on the action path.
	defer func() {
		result = nil
		ctx.RawSetString("data", lua.LNil)
	}()
	setter := func(name string, limit int) {
		ctx.RawSetString(name, L.NewFunction(func(L *lua.LState) int {
			s := L.CheckString(2)
			if result == nil || L.Get(1) != ctx || !validText(s, limit) {
				L.RaiseError("invalid command result")
			}
			if name == "notify" {
				result.Notify = s
			} else {
				result.Editor = s
			}
			return 0
		}))
	}
	setter("notify", 1024)
	setter("set_editor", 8192)
	if j.snapshot != nil {
		data, err := jsonTable(L, j.snapshot)
		if err != nil {
			ctx.RawSetString("unavailable", lua.LString("unavailable"))
		} else {
			ctx.RawSetString("data", data)
		}
	} else if j.unavailable != "" {
		ctx.RawSetString("unavailable", lua.LString(j.unavailable))
	}
	var invalid error
	ctx.RawSetString("open", L.NewFunction(func(L *lua.LState) int {
		if result == nil || L.GetTop() != 2 || L.Get(1) != ctx || result.Open != "" {
			L.RaiseError("invalid open call")
		}
		result.Open, result.Text, invalid = parseOpen(L.Get(2))
		if invalid != nil {
			L.RaiseError("invalid display blocks")
		}
		return 0
	}))
	// Keep the removed method nil for capability checks. If a legacy
	// invocation fails, report only static guidance, never a Lua traceback.
	legacy := false
	meta := L.NewTable()
	meta.RawSetString("__index", L.NewFunction(func(L *lua.LState) int {
		if L.Get(2) == lua.LString("panel") {
			legacy = true
		}
		return 0
	}))
	L.SetMetatable(ctx, meta)
	if err := v.call(fn, 0, ctx); err != nil {
		if invalid != nil {
			return invalid
		}
		if legacy {
			return errors.New("ctx:panel was removed; use ctx:open with kind, title and blocks")
		}
		return err
	}
	return nil
}

func (v *vm) render(prev snapshot) (snapshot, error) {
	out := snapshot{bindings: make(map[actionKey]string)}
	for area, renderers := range v.renderers {
		for _, r := range renderers {
			card, err := v.renderCard(r, area, prev, out)
			if err != nil {
				return snapshot{}, err
			}
			if card.Blocks == "" {
				continue
			}
			out.cards[area] = append(out.cards[area], card)
		}
	}
	return out, nil
}
