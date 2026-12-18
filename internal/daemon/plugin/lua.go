package plugin

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"time"

	lua "github.com/yuin/gopher-lua"
)

// The VM is for trusted local code. Deadlines guard Lua instructions, not
// memory allocations, parsing or long-running Go library functions.
const budget = 100 * time.Millisecond

var (
	errLua     = errors.New("Lua execution failed")
	errCompile = errors.New("cannot compile plugin")
	errSetup   = errors.New("setup failed")
)

// maxArrayIndex caps gopher-lua's dense array part. Its default (2^26) pads
// the array with nils up to any positive integer key below it, so ordinary
// plugin code such as counts[20260101] = 1 would allocate hundreds of MiB in
// one Go call that no deadline can interrupt. Larger keys use the hash part
// instead; the cost is that sequences longer than this lose array semantics
// (# and ipairs stop at the cap). This is a guard against an accidental
// allocation, not a memory sandbox.
const maxArrayIndex = 65536

// MaxArrayIndex is a package-level global of gopher-lua; set it once, before
// any VM exists, since tables read it on every access.
func init() { lua.MaxArrayIndex = maxArrayIndex }

type vm struct {
	id       string
	L        *lua.LState
	teardown *lua.LFunction
	accounts []Account // fixed for each setup, command or event and its render
	config   *lua.LTable
	state    pluginState
	post     func(string, lua.LValue) bool // scoped to one authorized event callback

	// Frozen at the end of setup, before publication to the manager.
	registering   bool
	commands      map[string]*lua.LFunction
	snapshots     map[string]SnapshotSource // opt-in by command name
	actions       map[string]*lua.LFunction // private callbacks, never slash commands
	events        map[string]*lua.LFunction
	payloads      map[string]bool
	meta          Info // public metadata from the exact source this VM loaded
	scriptHash    [sha256.Size]byte
	groupHash     [sha256.Size]byte
	renderers     [cardAreas][]renderer
	place         *lua.LFunction
	meters        *meterRenderer
	wantsAccounts bool
	backend       []BackendSubscription
	toolViews     []ToolView
	noToolViews   bool // plugins/config.json group sets "toolViews": false
}

func validEvent(name string) bool {
	switch name {
	case "turn.completed", "turn.failed", "turn.cancelled", "input.required", "approval.required":
		return true
	}
	return false
}

func load(dir, id string, accounts []Account, config map[string]any, validateView ToolViewValidator) (*vm, snapshot, error) {
	b, err := source(dir, id)
	if err != nil {
		return nil, snapshot{}, err
	}
	L := lua.NewState(lua.Options{SkipOpenLibs: true})
	v := &vm{
		id: id, L: L, accounts: accounts, state: pluginState{dir: dir, id: id},
		commands: make(map[string]*lua.LFunction), actions: make(map[string]*lua.LFunction), events: make(map[string]*lua.LFunction),
		snapshots: make(map[string]SnapshotSource), payloads: make(map[string]bool),
		scriptHash: sha256.Sum256(b), groupHash: configHash(config),
		noToolViews: config["toolViews"] == false,
	}
	var out snapshot
	v.meta.metadata(b)
	err = v.execute(context.Background(), func() error {
		openLibraries(L)
		chunk, err := L.Load(bytes.NewReader(b), id)
		if err != nil {
			return errCompile
		}
		if v.call(chunk, 1) != nil {
			return errLua
		}
		spec, ok := L.Get(-1).(*lua.LTable)
		if !ok || spec.RawGetString("id") != lua.LString(id) {
			return errors.New("plugin ID mismatch")
		}
		// Older plugins may only advertise a version in the returned table.
		if version, ok := spec.RawGetString("version").(lua.LString); ok && v.meta.Version == "" && validVersion.MatchString(string(version)) {
			v.meta.Version = string(version)
		}
		setup, ok := spec.RawGetString("setup").(*lua.LFunction)
		if !ok {
			return errors.New("missing setup function")
		}
		if fn := spec.RawGetString("teardown"); fn != lua.LNil {
			if v.teardown, ok = fn.(*lua.LFunction); !ok {
				return errors.New("invalid teardown function")
			}
		}
		v.config, err = jsonTable(L, config)
		if err != nil {
			return errPluginConfig
		}
		v.registering = true
		err = v.call(setup, 0, v.api(validateView))
		v.registering = false
		if err != nil {
			return errSetup
		}
		out, err = v.render()
		return err
	})
	if err != nil {
		L.Close()
		return nil, snapshot{}, err
	}
	return v, out, nil
}

// Expose a small subset, not the filesystem, environment, module system,
// debug, bytecode, dynamic evaluation, pattern matching or string.rep.
func openLibraries(L *lua.LState) {
	lua.OpenBase(L)
	lua.OpenMath(L)
	lua.OpenString(L)
	L.SetTop(0)
	globals := L.Get(lua.GlobalsIndex).(*lua.LTable)
	globals.ForEach(func(key, _ lua.LValue) {
		switch key.String() {
		case "assert", "error", "ipairs", "next", "pairs", "select", "tonumber", "tostring", "type",
			"math", "string", "_VERSION":
		default:
			globals.RawSet(key, lua.LNil)
		}
	})
	str := L.GetGlobal("string").(*lua.LTable)
	str.ForEach(func(key, _ lua.LValue) {
		switch key.String() {
		case "__index", "byte", "char", "len", "lower", "reverse", "sub", "upper":
		default:
			str.RawSet(key, lua.LNil)
		}
	})
	L.GetGlobal("math").(*lua.LTable).RawSetString("randomseed", lua.LNil)
}

// Never interpolate Lua errors or panics into diagnostics: even syntax
// errors, tracebacks and errors from built-ins can contain private data.
func (v *vm) execute(parent context.Context, fn func() error) (err error) {
	ctx, cancel := context.WithTimeout(parent, budget)
	defer cancel()
	defer func() {
		v.accounts = nil
		v.state.writable = false
		if recover() != nil {
			err = errLua
		}
		if ctx.Err() != nil {
			err = errors.New("plugin interrupted or timed out")
		}
	}()
	v.L.SetContext(ctx)
	defer v.L.RemoveContext()
	defer v.L.SetTop(0)
	return fn()
}

func (v *vm) call(fn *lua.LFunction, n int, args ...lua.LValue) error {
	if err := v.L.CallByParam(lua.P{Fn: fn, NRet: n, Protect: true}, args...); err != nil {
		return errLua
	}
	return nil
}

func (v *vm) handle(j job, accounts []Account) (Result, snapshot, error) {
	v.accounts = accounts
	ctx := cmp.Or(j.ctx, context.Background())
	var result Result
	var out snapshot
	err := v.execute(ctx, func() error {
		v.state.writable = j.event != "" || j.name != ""
		if j.event != "" {
			e := v.L.NewTable()
			for k, value := range j.data {
				e.RawSetString(k, lua.LString(value))
			}
			e.RawSetString("event", lua.LString(j.event))
			if v.callEvent(j, e) != nil {
				return errLua
			}
		} else if j.name != "" {
			fn := v.commands[j.name]
			if j.private {
				fn = v.actions[j.name]
			}
			if v.callCommand(fn, j, &result) != nil {
				return errLua
			}
		}
		v.state.writable = false
		var err error
		out, err = v.render()
		return err
	})
	if err != nil {
		return Result{}, snapshot{}, err
	}
	return result, out, nil
}

func (v *vm) shutdown() {
	defer v.L.Close()
	if v.teardown != nil {
		_ = v.execute(context.Background(), func() error { return v.call(v.teardown, 0) })
	}
}
