package plugin

import (
	"bytes"

	lua "github.com/yuin/gopher-lua"
)

// Check is an offline check for one configured plugin. Never open a live
// manager or execute a chunk to learn its version in doctor.
func Check(dir, id string) (version, problem string) {
	b, err := source(dir, id)
	if err != nil {
		return "", "source"
	}
	if _, err := readConfig(dir); err != nil {
		return "", "config"
	}
	state := pluginState{dir: dir, id: id}
	if _, err := state.read(); err != nil {
		return "", "state"
	}
	L := lua.NewState(lua.Options{SkipOpenLibs: true})
	defer L.Close()
	if _, err := L.Load(bytes.NewReader(b), id); err != nil {
		return "", "compile"
	}
	return "", ""
}
