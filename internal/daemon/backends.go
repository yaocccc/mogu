package daemon

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/view"
)

// BackendConfig is read from the daemon owner's configuration only. Root is
// a native store directory, not a cwd-relative project setting.
type BackendConfig struct {
	ID      string `json:"id"`
	Driver  string `json:"driver"`
	Name    string `json:"name,omitempty"`
	Short   string `json:"short,omitempty"`
	Enabled bool   `json:"enabled"`
	Bin     string `json:"bin,omitempty"`
	Root    string `json:"root,omitempty"`
}

// BackendOverride applies explicit startup options to one enabled instance.
// An override cannot enable an adapter or participate in discovery.
type BackendOverride struct {
	Bin, Root string
	Args      []string
}

const (
	DefaultHandoffBytes  = 256 << 10 // hard ceiling for adaptive planning
	maxBackendShortWidth = 3         // terminal display columns
	maxBackendShortBytes = 16        // bounded UTF-8 byte length
)

var (
	backendID   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)
	logoRefExpr = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
)

func validLogoRef(logo string) bool {
	return logo != "" && logoRefExpr.MatchString(logo)
}

func isVariationSelector(r rune) bool {
	return (r >= 0xFE00 && r <= 0xFE0F) ||
		(r >= 0xE0100 && r <= 0xE01EF) ||
		(r >= 0x180B && r <= 0x180F)
}

func isInvisibleFiller(r rune) bool {
	switch r {
	case 0x034F, // combining grapheme joiner
		0x115E, 0x115F, 0x1160, // Hangul fillers
		0x2060, // word joiner
		0x2800, // Braille pattern blank
		0x3164, // Hangul filler
		0xFFA0: // halfwidth Hangul filler
		return true
	}
	return false
}

// validateBackendShort checks a configured backends[].short value. Empty means
// unset (inherit driver defaults). Non-empty values must be valid single-line
// printable UTF-8 with no control, ANSI, whitespace, or invisible formatting
// characters, at most 16 bytes, and 1 to 3 terminal display columns wide.
func validateBackendShort(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if !utf8.ValidString(raw) {
		return "", errors.New("must be valid UTF-8")
	}
	if len(raw) > maxBackendShortBytes {
		return "", fmt.Errorf("must be at most %d UTF-8 bytes", maxBackendShortBytes)
	}
	if strings.ContainsRune(raw, '\x1b') || ansi.Strip(raw) != raw {
		return "", errors.New("must not contain ANSI escape sequences")
	}
	for i, r := range raw {
		switch {
		case r == '\n' || r == '\r' || r == 0x2028 || r == 0x2029:
			return "", errors.New("must be single-line")
		case unicode.IsControl(r):
			return "", errors.New("must not contain control characters")
		case unicode.IsSpace(r):
			return "", errors.New("must not contain whitespace")
		case unicode.Is(unicode.Cf, r) || isVariationSelector(r) || isInvisibleFiller(r):
			return "", errors.New("must not contain invisible or formatting characters")
		case !unicode.IsPrint(r):
			return "", errors.New("must contain only printable characters")
		case i == 0 && unicode.IsMark(r):
			return "", errors.New("must not start with a combining mark")
		}
	}
	width := ansi.StringWidth(raw)
	if width < 1 || width > maxBackendShortWidth {
		return "", fmt.Errorf("must be 1 to %d terminal display columns (got %d)", maxBackendShortWidth, width)
	}
	return raw, nil
}

func backendIdentities(reg *driver.Registry) map[string]view.BackendIdentity {
	instances := reg.Instances()
	if len(instances) == 0 {
		return nil
	}
	out := make(map[string]view.BackendIdentity, len(instances))
	for _, i := range instances {
		short, logo := i.Short, i.Logo
		if short == "" || logo == "" {
			if f, ok := backend.Lookup(i.Kind); ok {
				if short == "" {
					short = f.Identity.Short
				}
				if logo == "" {
					logo = f.Identity.Logo
				}
			}
		}
		if !validLogoRef(logo) {
			logo = ""
		}
		if _, err := validateBackendShort(short); err != nil {
			short = ""
		}
		out[i.ID] = view.BackendIdentity{
			Name:  i.Label,
			Short: short,
			Logo:  logo,
		}
	}
	return out
}

func backendDefault(f backend.Factory) BackendConfig {
	return BackendConfig{ID: f.Kind, Driver: f.Kind, Name: f.Name, Enabled: true}
}

// AvailableBackends lists all linked adapters without probing the host.
// The implicit default comes first, followed by the remaining kinds in order.
func AvailableBackends() []BackendConfig {
	var entries []BackendConfig
	for _, f := range backend.Factories() {
		entries = append(entries, backendDefault(f))
	}
	return entries
}

func backendEntries(cfg Config) []BackendConfig {
	if cfg.BackendConfigs != nil {
		return cfg.BackendConfigs
	}
	var entries []BackendConfig
	for _, f := range backend.Factories() {
		b := backendDefault(f)
		if !f.Implicit {
			if !cfg.AutoBackends || f.Detect == nil {
				continue
			}
			bin, found := f.Detect()
			if !found {
				continue
			}
			b.Bin = bin
		}
		entries = append(entries, b)
	}
	return entries
}

func fileStore(d driver.Driver) nativeFileStore {
	if !backend.StorageOf(d).Files {
		return nil
	}
	store, _ := d.(nativeFileStore)
	return store
}

func deletionStore(d driver.Driver) nativeDeleter {
	if !backend.StorageOf(d).Deletion {
		return nil
	}
	store, _ := d.(nativeDeleter)
	return store
}

func configureBackends(cfg *Config) (*driver.Registry, error) {
	if cfg.HandoffBytes == 0 {
		cfg.HandoffBytes = DefaultHandoffBytes
		cfg.autoHandoff = true
	}
	if cfg.HandoffBytes < 1 || cfg.HandoffBytes > 16<<20 {
		return nil, errors.New("handoff.maxBytes must be positive and within the protocol frame limit")
	}
	cfg.fileRoot, cfg.backendRoots = "", nil
	registry := cfg.Backends
	if registry != nil {
		if cfg.BackendConfigs != nil || len(cfg.BackendOverrides) != 0 {
			return nil, errors.New("cannot combine injected registry with backends configuration or overrides")
		}
		for _, i := range registry.Instances() {
			s := backend.StorageOf(i.Driver)
			if s.Root != "" {
				cfg.backendRoots = append(cfg.backendRoots, s.Root)
			}
			if s.Files {
				cfg.fileRoot = cmp.Or(cfg.fileRoot, s.Root)
			}
		}
	} else {
		var err error
		registry, err = assembleBackends(cfg)
		if err != nil {
			return nil, err
		}
	}
	if instances := registry.Instances(); cfg.DefaultBackend == "" && len(instances) != 0 {
		cfg.DefaultBackend = instances[0].ID
	}
	if _, ok := registry.Lookup(cfg.DefaultBackend); cfg.DefaultBackend != "" && !ok {
		return nil, errors.New("defaultBackend: not an enabled instance")
	}
	for id := range cfg.BackendOverrides {
		if _, ok := registry.Lookup(id); !ok {
			return nil, errors.New("backend override: not an enabled instance")
		}
	}
	return registry, nil
}

func assembleBackends(cfg *Config) (*driver.Registry, error) {
	// Never fall back to a cwd-relative cache or write into an agent store.
	var usageCacheDir string
	if cfg.StateDir != "" {
		if dir, err := filepath.Abs(cfg.StateDir); err == nil {
			usageCacheDir = filepath.Join(dir, "cache")
		}
	}
	used := map[string]bool{}
	stores := map[string]string{}
	labels := map[string]int{}
	var instances []driver.Instance
	for n, b := range backendEntries(*cfg) {
		loc := fmt.Sprintf("backends[%d]", n)
		if !backendID.MatchString(b.ID) || used[b.ID] {
			return nil, fmt.Errorf("%s.id: invalid or duplicate instance ID", loc)
		}
		used[b.ID] = true
		f, ok := backend.Lookup(b.Driver)
		if !ok {
			return nil, fmt.Errorf("%s.driver: unsupported driver", loc)
		}
		if err := backend.ValidatePaths(b.Bin, b.Root); err != nil {
			return nil, fmt.Errorf("%s.%w", loc, err)
		}
		short, err := validateBackendShort(b.Short)
		if err != nil {
			return nil, fmt.Errorf("%s.short: %w", loc, err)
		}
		if !b.Enabled {
			continue
		}
		o := backend.Options{Bin: b.Bin, Root: b.Root, FileAliases: cfg.fileRoot == "",
			UsageCacheDir: usageCacheDir, UsageTransport: usageTransport}
		override, explicit := cfg.BackendOverrides[b.ID]
		auto := cfg.BackendConfigs == nil && !f.Implicit
		// Only a healthy, distinct auto-detected store is an override target.
		// Neither an explicit executable nor a root may create a candidate.
		var r backend.Result
		if auto {
			r, err = f.Configure(o)
			if err != nil || r.Health != driver.Ready || stores[r.Root] != "" {
				continue
			}
		}
		if !auto || explicit {
			o.Bin, o.Root, o.Args = cmp.Or(override.Bin, b.Bin), cmp.Or(override.Root, b.Root), override.Args
			r, err = f.Configure(o)
			if err != nil {
				return nil, fmt.Errorf("%s.%w", loc, err)
			}
		}
		if r.Root != "" {
			if prev := stores[r.Root]; prev != "" {
				return nil, fmt.Errorf("%s.root: native store already assigned to %q", loc, prev)
			}
			stores[r.Root] = b.ID
			if r.Root != b.Root {
				cfg.backendRoots = append(cfg.backendRoots, r.Root)
			}
		}
		if o.Root != "" && o.Root != r.Root && o.Root != b.Root {
			cfg.backendRoots = append(cfg.backendRoots, o.Root)
		}
		shortConfigured := short != ""
		if !shortConfigured {
			short = f.Identity.Short
		}
		i := driver.Instance{ID: b.ID, Kind: b.Driver, Label: cmp.Or(strings.TrimSpace(b.Name), b.ID),
			Short: short, ShortConfigured: shortConfigured, Logo: f.Identity.Logo,
			Driver: r.Driver, Health: r.Health, HealthReason: r.Reason}
		if i.Driver != nil {
			i.Capabilities = f.Capabilities
			if s := backend.StorageOf(i.Driver); s.Files {
				cfg.fileRoot = cmp.Or(cfg.fileRoot, s.Root)
			}
		}
		labels[i.Label]++
		instances = append(instances, i)
	}
	for n, i := range instances {
		if labels[i.Label] > 1 {
			instances[n].Label = fmt.Sprintf("%s (%s)", i.Label, i.ID)
		}
	}
	return driver.NewRegistry(instances...)
}

// BackendCheck contains only public identifiers and safe local diagnostics.
// Available says nothing about the account, models or service availability.
type BackendCheck struct {
	ID        string `json:"id"`
	Driver    string `json:"driver"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

// CheckBackends resolves the startup defaults without opening a catalog. The
// adapter constructors only check paths and build in-memory driver values.
func CheckBackends(file FileConfig) (string, []BackendCheck, error) {
	cfg := Config{BackendConfigs: file.Backends, DefaultBackend: file.DefaultBackend, AutoBackends: true}
	registry, err := configureBackends(&cfg)
	if err != nil {
		return "", nil, err
	}
	var checks []BackendCheck
	for _, i := range registry.Instances() {
		b := BackendCheck{ID: i.ID, Driver: i.Kind, Available: i.Health == driver.Ready, Reason: i.HealthReason}
		if f, ok := backend.Lookup(i.Kind); ok && b.Available && f.Check != nil {
			b.Available, b.Reason = f.Check(i.Driver)
		}
		checks = append(checks, b)
	}
	return cfg.DefaultBackend, checks, nil
}

// FileRoot is the primary file store advertised in private discovery.
func (s *Server) FileRoot() string { return s.cfg.fileRoot }
