package toolview

import (
	"encoding/json"
	"io/fs"
	"path"

	"github.com/yaocccc/mogu/internal/daemon/backend/tooldefs"
)

type driverRules struct {
	QualifiedNames bool
}

// An adapter without tool declarations is not a valid plugin target.
var drivers = loadDrivers()

func loadDrivers() map[string]driverRules {
	files, err := fs.Glob(tooldefs.Files, "*/tools.json")
	if err != nil {
		panic(err)
	}
	rules := make(map[string]driverRules, len(files))
	for _, file := range files {
		data, err := tooldefs.Files.ReadFile(file)
		if err != nil {
			panic(err)
		}
		var r driverRules
		if err := json.Unmarshal(data, &r); err != nil {
			panic(file + ": " + err.Error())
		}
		kind := path.Dir(file)
		if !identifier.MatchString(kind) {
			panic("invalid tool driver: " + kind)
		}
		rules[kind] = r
	}
	return rules
}

// Host templates use the plugin grammar, but provide presentation only. Compile
// once from the binary, independently of plugin discovery and Lua lifecycle.
var defaults = loadDefaults()

func loadDefaults() *Registry {
	files, err := fs.Glob(tooldefs.Files, "*/card-*.json")
	if err != nil {
		panic(err)
	}
	r := New()
	for _, file := range files {
		data, err := tooldefs.Files.ReadFile(file)
		if err != nil {
			panic(err)
		}
		t, err := Compile("host", data)
		if err != nil {
			panic(file + ": " + err.Error())
		}
		t.plugin = "@host" // outside the plugin ID grammar
		dir := path.Dir(file)
		for _, target := range t.targets {
			if target.driver != dir {
				panic("foreign host tool view: " + target.driver + ":" + target.tool)
			}
			if r.cards[target] != nil {
				panic("duplicate host tool view: " + target.driver + ":" + target.tool)
			}
			r.cards[target] = t
		}
	}
	return r
}

// Defaults is the immutable registry used even when plugins are disabled.
func Defaults() *Registry { return defaults }

// WithDefaults resolves plugin conflicts first. A winning plugin replaces the
// host card, even when its guard later fails.
func WithDefaults(templates ...*Template) *Registry {
	r := New(templates...)
	for target, t := range defaults.cards {
		if r.cards[target] == nil {
			r.cards[target] = t
		}
	}
	return r
}
