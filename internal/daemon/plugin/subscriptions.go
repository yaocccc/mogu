package plugin

import lua "github.com/yuin/gopher-lua"

// Plan contains public display values only. Known and CreditsKnown
// distinguish a zero percentage or balance from a missing value.
type Plan struct {
	InstanceID, Provider string
	Label, Short         string
	WindowMinutes        int64
	RemainingPercent     float64
	Known                bool
	Credits              float64
	CreditsKnown         bool
	UnlimitedCredits     bool
	ResetAt              int64
	Item                 string // stable per-provider item key, exposed as plan.item
}

// UsageSource identifies one reported usage item that a plugin should not see.
type UsageSource struct {
	InstanceID string `json:"instanceId"`
	Provider   string `json:"provider"`
	Item       string `json:"item"`
}

// Account never contains credentials, native account IDs or storage paths.
type Account struct {
	InstanceID, Driver, Provider, Type, Username string
}

type inputs struct {
	plans    []Plan
	accounts []Account
	// disabled maps plugin IDs to hidden usage items. Replaced, never mutated.
	disabled    map[string]map[UsageSource]struct{}
	disabledGen uint64
}

type sources uint8

const (
	usageSource sources = 1 << iota
	accountsSource
)

// A setup declaration is the only way to enable a data source. Reads are
// local and build fresh tables even when two calls share the same snapshot.
func (v *vm) sourceAPI(source sources, name string, list func() *lua.LTable) *lua.LTable {
	api := v.L.NewTable()
	api.RawSetString("subscribe", v.L.NewFunction(func(L *lua.LState) int {
		if !v.registering || L.GetTop() != 0 {
			L.RaiseError("invalid subscription")
		}
		v.sources |= source
		return 0
	}))
	api.RawSetString(name, v.L.NewFunction(func(L *lua.LState) int {
		if L.GetTop() != 0 {
			L.RaiseError("expected no arguments")
		}
		if v.sources&source == 0 {
			L.Push(L.NewTable())
		} else {
			L.Push(list())
		}
		return 1
	}))
	return api
}

func (v *vm) planList() *lua.LTable {
	list := v.L.NewTable()
	hidden := v.inputs.disabled[v.id]
	for _, p := range v.inputs.plans {
		if _, off := hidden[UsageSource{p.InstanceID, p.Provider, p.Item}]; off {
			continue
		}
		item := v.L.NewTable()
		item.RawSetString("instanceId", lua.LString(p.InstanceID))
		item.RawSetString("provider", lua.LString(p.Provider))
		item.RawSetString("label", lua.LString(p.Label))
		if p.Item != "" {
			item.RawSetString("item", lua.LString(p.Item))
		}
		if p.Short != "" {
			item.RawSetString("short", lua.LString(p.Short))
		}
		if p.WindowMinutes > 0 {
			item.RawSetString("windowMinutes", lua.LNumber(p.WindowMinutes))
		}
		if p.CreditsKnown {
			item.RawSetString("credits", lua.LNumber(p.Credits))
		}
		if p.UnlimitedCredits {
			item.RawSetString("unlimitedCredits", lua.LTrue)
		}
		if p.Known {
			item.RawSetString("remainingPercent", lua.LNumber(p.RemainingPercent))
		}
		if p.ResetAt > 0 {
			item.RawSetString("resetAt", lua.LNumber(p.ResetAt))
		}
		list.Append(item)
	}
	return list
}

func (v *vm) accountList() *lua.LTable {
	list := v.L.NewTable()
	for _, a := range v.inputs.accounts {
		item := v.L.NewTable()
		item.RawSetString("instanceId", lua.LString(a.InstanceID))
		item.RawSetString("driver", lua.LString(a.Driver))
		item.RawSetString("provider", lua.LString(a.Provider))
		item.RawSetString("type", lua.LString(a.Type))
		if a.Username != "" {
			item.RawSetString("username", lua.LString(a.Username))
		}
		list.Append(item)
	}
	return list
}
