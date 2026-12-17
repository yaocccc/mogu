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
	cards     [cardAreas][]Card
	meters    []MeterCard
	placement string
	backend   []BackendSubscription
	footer    Footer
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
	api.RawSetString("usage", v.sourceAPI(usageSource, "plans", v.planList))
	api.RawSetString("accounts", v.sourceAPI(accountsSource, "list", v.accountList))
	backend := L.NewTable()
	backend.RawSetString("subscribe", L.NewFunction(v.subscribeBackend))
	api.RawSetString("backend", backend)
	tools := L.NewTable()
	tools.RawSetString("view", L.NewFunction(v.registerToolView(validateView)))
	api.RawSetString("tools", tools)
	plan := L.NewTable()
	plan.RawSetString("place", L.NewFunction(func(L *lua.LState) int {
		if !v.registering || v.place != nil || L.GetTop() != 1 {
			L.RaiseError("invalid plan placement registration")
		}
		v.place = L.CheckFunction(1)
		return 0
	}))
	api.RawSetString("plan", plan)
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
	maxCards, maxTitle, meterName := 8, 128, "meters"
	if area == sidebar {
		maxCards, maxTitle, meterName = 2, 64, "footer"
	}
	api.RawSetString(meterName, L.NewFunction(v.registerMeters(area)))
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
	if j.actionID != "" {
		return v.call(fn, 0, ctx)
	}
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
	ctx.RawSetString("panel", L.NewFunction(func(L *lua.LState) int {
		if result == nil || L.GetTop() != 2 || L.Get(1) != ctx {
			L.RaiseError("invalid panel call")
		}
		b, err := encodePanel(L.Get(2))
		if err != nil || len(b) == 0 || b[0] != '{' {
			L.RaiseError("invalid panel")
		}
		result.Panel = string(b)
		return 0
	}))
	return v.call(fn, 0, ctx)
}

func (v *vm) render() (snapshot, error) {
	var out snapshot
	for area, renderers := range v.renderers {
		for _, r := range renderers {
			card, err := v.renderCard(r, area)
			if err != nil {
				return snapshot{}, err
			}
			if area == sidebar && card.Text == "" {
				continue
			}
			out.cards[area] = append(out.cards[area], card)
		}
	}
	// Clients already have their own session's plan. Only ask Lua where
	// to show it, never pass the plugin any plan or session data.
	if v.place != nil {
		top := v.L.GetTop()
		if v.call(v.place, lua.MultRet) != nil || v.L.GetTop() != top+1 {
			return snapshot{}, errors.New("plan placement failed")
		}
		p, ok := v.L.Get(-1).(lua.LString)
		v.L.Pop(1)
		if !ok || (p != "sidebar" && p != "floating") {
			return snapshot{}, errors.New("invalid plan placement")
		}
		out.placement = string(p)
	}
	for _, area := range []int{sidebar, dashboard} {
		r := v.meters[area]
		if r == nil {
			continue
		}
		limit := 64
		if area == sidebar {
			limit = 8
		}
		meters, err := renderRows(v, r.fn, limit, readMeter)
		if err != nil {
			return snapshot{}, err
		}
		var details []FooterDetail
		if r.details != nil {
			details, err = renderRows(v, r.details, 64, readFooterDetail)
			if err != nil {
				return snapshot{}, err
			}
		}
		if area == sidebar {
			f := Footer{Title: r.title, TitleZh: r.titleZh, Variant: r.variant, Popover: r.popover, Meters: meters, Details: details}
			if f.visible() {
				out.footer = f
			}
		} else if len(meters) != 0 {
			out.meters = []MeterCard{{
				ID: v.id, Title: r.title, TitleZh: r.titleZh, Variant: r.variant, Popover: r.popover,
				Meters: meters, Details: details,
			}}
		}
	}
	return out, nil
}
