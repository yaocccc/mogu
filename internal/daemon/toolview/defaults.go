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
		t.plugin = "@host" // outside the plugin ID grammar
		for _, key := range t.keys {
			if r.templates["card"][key] != nil {
				panic("duplicate host tool view: " + key)
			}
			r.templates["card"][key] = t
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
	for key, t := range defaults.templates["card"] {
		if r.templates["card"][key] == nil {
			r.templates["card"][key] = t
		}
	}
	return r
}
