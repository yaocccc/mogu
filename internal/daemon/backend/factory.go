// Package backend links the built-in adapters. Each adapter registers its
// factory from a file in this package; registration never probes the host.
package backend

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

type Options struct {
	Bin, Root      string
	Args           []string
	FileAliases    bool
	UsageCacheDir  string
	UsageTransport http.RoundTripper
}

// Result may retain a reader even when the writer is unavailable. Root
// identifies the native store (canonical when accessible), even if offline.
// Reason and configuration errors must be safe for public diagnostics.
type Result struct {
	Driver driver.Driver
	Root   string
	Health driver.Health
	Reason string
}

// Factory describes one linked kind. Only the implicit kind is enabled by
// default; providing Detect opts into automatic discovery. configure must
// only inspect local configuration and construct in-memory driver values.
type Factory struct {
	// Tools lists disableable names; suggestions only when CustomNames is true.
	Tools        []string
	CustomNames  bool
	ToolHook     func(driver.Driver) ToolHookManager // optional, exact native driver only
	Kind, Name   string
	Identity     driver.Identity
	Implicit     bool
	order        int // optional factory order for discovery and the numbered init menu
	Detect       func() (bin string, found bool)
	Capabilities driver.Capabilities
	Projection   Projection
	Index        driver.IndexPolicy
	args         func([]string) ([]string, error)
	configure    func(Options) (Result, error)
	storage      func(driver.Driver) Storage
	Check        func(driver.Driver) (bool, string)
}

// ToolHookManager owns both the path and the template. No client-provided
// path or command is used to modify native configuration.
type ToolHookManager interface {
	ToolHookPath() string
	ToolHookStatus() proto.BackendToolHook
	SetToolHook(install bool) (changed bool, err error)
}

var factories []Factory

func register(f Factory) {
	if f.Kind == "" || f.configure == nil {
		panic("incomplete backend factory")
	}
	for _, existing := range factories {
		if existing.Kind == f.Kind || existing.Implicit && f.Implicit {
			panic("duplicate backend kind or implicit default")
		}
	}
	factories = append(factories, f)
	slices.SortFunc(factories, func(a, b Factory) int {
		if a.Implicit != b.Implicit {
			if a.Implicit {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.order, b.order), cmp.Compare(a.Kind, b.Kind))
	})
}

func Factories() []Factory { return slices.Clone(factories) }

func Lookup(kind string) (Factory, bool) {
	for _, f := range factories {
		if f.Kind == kind {
			return f, true
		}
	}
	return Factory{}, false
}

// Projection describes the native history and event format, even when an
// instance is offline. It cannot authorize opening, writing or settling a turn.
type Projection struct {
	RecordedContext bool // verifies context against a complete native branch
	EventualHistory bool // metadata reader can lag the writer's stable cursor
	LiveContext     bool // usage is only available from live token observations
	TurnProgress    bool // derive work from keyed events rather than native frames
	FirstCallKnown  bool // accepting a turn implies at least one model call
}

func ProjectionFor(kind string) Projection {
	f, _ := Lookup(kind)
	return f.Projection
}

func detectExecutable(name string) (string, bool) {
	// A relative PATH entry must not let a project supply a command.
	bin, err := exec.LookPath(name)
	return bin, err == nil && filepath.IsAbs(bin)
}

// ValidatePaths checks configuration syntax only, including disabled entries.
func ValidatePaths(bin, root string) error {
	if root != "" && (!filepath.IsAbs(root) || strings.ContainsRune(root, 0)) {
		return errors.New("root: absolute native directory required")
	}
	if strings.ContainsRune(bin, 0) || strings.ContainsAny(bin, `/\`) && !filepath.IsAbs(bin) {
		return errors.New("bin: use an executable name or absolute path")
	}
	return nil
}

func (f Factory) Configure(o Options) (Result, error) {
	if err := ValidatePaths(o.Bin, o.Root); err != nil {
		return Result{}, err
	}
	if len(o.Args) > 0 {
		if f.args == nil {
			return Result{}, errors.New("args: backend does not support startup arguments")
		}
		args, err := f.args(o.Args)
		if err != nil {
			return Result{}, fmt.Errorf("args: %w", err)
		}
		o.Args = args
	}
	return f.configure(o)
}

// Storage grants authority to an exact native driver, never to a wrapper
// with promoted methods. This check also applies to injected registries.
type Storage struct {
	Root            string
	Files, Deletion bool
}

func StorageOf(d driver.Driver) Storage {
	for _, f := range factories {
		if f.storage != nil {
			if s := f.storage(d); s.Root != "" {
				return s
			}
		}
	}
	return Storage{}
}
