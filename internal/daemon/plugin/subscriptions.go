package plugin

import lua "github.com/yuin/gopher-lua"

// Account never contains credentials, native account IDs or storage paths.
type Account struct {
	InstanceID, Driver, Provider, Type, Username string
}

// Only setup can subscribe. Every read builds fresh tables from the
// account snapshot shared by the callback and its render.
func (v *vm) accountsAPI() *lua.LTable {
	api := v.L.NewTable()
	api.RawSetString("subscribe", v.L.NewFunction(func(L *lua.LState) int {
		if !v.registering || L.GetTop() != 0 {
			L.RaiseError("invalid subscription")
		}
		v.wantsAccounts = true
		return 0
	}))
	api.RawSetString("list", v.L.NewFunction(func(L *lua.LState) int {
		if L.GetTop() != 0 {
			L.RaiseError("expected no arguments")
		}
		L.Push(v.accountList())
		return 1
	}))
	return api
}

func (v *vm) accountList() *lua.LTable {
	list := v.L.NewTable()
	if !v.wantsAccounts {
		return list
	}
	for _, a := range v.accounts {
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
