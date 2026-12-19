package plugin

import (
	"crypto/rand"
	"errors"

	lua "github.com/yuin/gopher-lua"
)

const contextHost = "header.ctx_stat"

var errHostBinding = errors.New("plugin binding no longer available")

type HostBinding struct{ Command, ID string }

func (v *vm) registerBinding(L *lua.LState) int {
	if !v.registering || L.GetTop() != 2 || L.Get(1) != lua.LString(contextHost) || v.contextCommand != "" {
		L.RaiseError("invalid host binding")
	}
	spec := L.CheckTable(2)
	command, ok := spec.RawGetString("command").(lua.LString)
	if !ok || !validCommand.MatchString(string(command)) {
		L.RaiseError("invalid binding command")
	}
	spec.ForEach(func(k, _ lua.LValue) {
		if k != lua.LString("command") {
			L.RaiseError("invalid binding option")
		}
	})
	// Check the target after onLoad so declaration order doesn't matter.
	v.contextCommand = string(command)
	return 0
}

// An ID belongs to an uninterrupted winning VM, not just a command name.
// A former winner regaining ownership must not resurrect old activations.
func hostBindings(old, next map[string]*instance, previous map[string]HostBinding) map[string]HostBinding {
	var winner *instance
	for _, p := range next {
		if p.contextCommand != "" && (winner == nil || p.id < winner.id) {
			winner = p
		}
	}
	if winner == nil {
		return nil
	}
	command := winner.id + "." + winner.contextCommand
	if old[winner.id] == winner && previous[contextHost].Command == command {
		return previous
	}
	return map[string]HostBinding{contextHost: {Command: command, ID: rand.Text()}}
}
