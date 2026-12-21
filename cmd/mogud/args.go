package main

import (
	"errors"
	"flag"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon"
)

type backendOptions struct {
	overrides map[string]daemon.BackendOverride
	err       error
}

// Only collect explicit overrides. The daemon resolves enabled instances and
// validates each complete argument list with its driver before startup.
func backendFlags(flags *flag.FlagSet) *backendOptions {
	opts := &backendOptions{overrides: make(map[string]daemon.BackendOverride)}
	add := func(name, usage string, set func(*daemon.BackendOverride, string)) {
		flags.Func(name, usage+" for enabled instance `ID=VALUE` (repeatable)", func(pair string) error {
			id, value, ok := strings.Cut(pair, "=")
			if !ok || id == "" || value == "" {
				// flag prints the raw value on callback errors. Report only
				// the first malformed option after Parse instead.
				if opts.err == nil {
					opts.err = errors.New("--" + name + ": expected ID=VALUE with nonempty ID and value")
				}
				return nil
			}
			o := opts.overrides[id]
			set(&o, value)
			opts.overrides[id] = o
			return nil
		})
	}
	add("backend-bin", "override executable", func(o *daemon.BackendOverride, v string) { o.Bin = v })
	add("backend-root", "override absolute storage root", func(o *daemon.BackendOverride, v string) { o.Root = v })
	add("backend-arg", "append one startup argument", func(o *daemon.BackendOverride, v string) { o.Args = append(o.Args, v) })
	return opts
}
