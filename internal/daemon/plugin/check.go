package plugin

import (
	"bytes"

	lua "github.com/yuin/gopher-lua"
)

// Check is an offline check for one configured plugin. Never open a live
// manager or execute a chunk, setup, renderer or callback in doctor.
func Check(dir, id string) (version, problem string) {
	b, err := source(dir, id)
	if err != nil {
		return "", "source"
	}
	var info Info
	info.metadata(b)
	if _, err := readConfig(dir); err != nil {
		return info.Version, "config"
	}
	state := pluginState{dir: dir, id: id}
	if _, err := state.read(); err != nil {
		return info.Version, "state"
	}
	L := lua.NewState(lua.Options{SkipOpenLibs: true})
	defer L.Close()
	if _, err := L.Load(bytes.NewReader(b), id); err != nil {
		return info.Version, "compile"
	}
	return info.Version, ""
}
