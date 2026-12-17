package toolview

import "embed"

// Host templates use the plugin grammar, but provide presentation only. Compile
// once from the binary, independently of plugin discovery and Lua lifecycle.
//
//go:embed defaults/*.json
var declarations embed.FS

var defaults = loadDefaults()

func loadDefaults() *Registry {
	entries, err := declarations.ReadDir("defaults")
	if err != nil {
		panic(err)
	}
	r := New()
	for _, entry := range entries {
		data, err := declarations.ReadFile("defaults/" + entry.Name())
		if err != nil {
			panic(err)
		}
		t, err := Compile("host", data)
		if err != nil {
			panic(entry.Name() + ": " + err.Error())
		}
		if t.root.get("subsession") != nil || t.root.get("usage") != nil {
			panic(entry.Name() + ": host templates must be display-only")
		}
		t.plugin = "@host" // outside the plugin ID grammar
		for _, key := range t.keys {
			if r.templates[key] != nil {
				panic("duplicate host tool view: " + key)
			}
			r.templates[key] = t
		}
	}
	return r
}

// Defaults is the immutable registry used even when plugins are disabled.
func Defaults() *Registry { return defaults }

// WithDefaults resolves plugin conflicts first. A winning plugin replaces the
// whole declaration, even when its guard later fails or omits a card or detail.
func WithDefaults(templates ...*Template) *Registry {
	r := New(templates...)
	for key, t := range defaults.templates {
		if r.templates[key] == nil {
			r.templates[key] = t
		}
	}
	return r
}
