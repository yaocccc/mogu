package daemon

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// BackendConfig is read from the daemon owner's configuration only. Root is
// the Pi agent directory or CODEX_HOME, not a cwd-relative project setting.
type BackendConfig struct {
	ID      string `json:"id"`
	Driver  string `json:"driver"`
	Name    string `json:"name,omitempty"`
	Enabled bool   `json:"enabled"`
	Bin     string `json:"bin,omitempty"`
	Root    string `json:"root,omitempty"`
}

const DefaultHandoffBytes = 256 << 10 // hard ceiling for adaptive planning

var backendID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

// Keep the primary Pi reader and default even when its executable is offline.
// Only probe known commands on the host PATH. A relative PATH entry must
// never allow a project to supply the executable for a metadata scan.
func backendEntries(cfg Config) []BackendConfig {
	if cfg.BackendConfigs != nil {
		return cfg.BackendConfigs
	}
	entries := []BackendConfig{{ID: "pi", Driver: "pi", Name: "Pi", Enabled: true}}
	if cfg.AutoBackends {
		if bin, err := exec.LookPath("codex"); err == nil && filepath.IsAbs(bin) {
			entries = append(entries, BackendConfig{ID: "codex", Driver: "codex", Name: "Codex App Server", Enabled: true, Bin: bin})
		}
	}
	return entries
}

// Native storage authority belongs to the configured adapter itself, not
// to a wrapper that embeds its methods. Apply the same gate to injected
// registries and do not require a running writer for offline reads.
func fileStore(d driver.Driver) nativeFileStore {
	if p, ok := d.(*pi.Driver); ok && p != nil {
		return p
	}
	return nil
}

func deletionStore(d driver.Driver) nativeDeleter {
	if c, ok := d.(*codex.Driver); ok && c != nil {
		return c
	}
	return nil
}

func dashboardStore(d driver.Driver) (string, session.DashboardSource) {
	switch v := d.(type) {
	case *pi.Driver:
		if v != nil {
			root := v.Config().AgentDir
			return root, session.DashboardSource{AgentDir: root}
		}
	case *codex.Driver:
		if v != nil {
			return v.DiscoveryNamespace(), session.DashboardSource{CodexHome: v.DashboardHome}
		}
	}
	return "", session.DashboardSource{}
}

// Pin file aliases to the first configured Pi store, independently of routing.
func configureBackends(cfg *Config) (*driver.Registry, error) {
	if cfg.HandoffBytes == 0 {
		cfg.HandoffBytes = DefaultHandoffBytes
		cfg.autoHandoff = true
	}
	if cfg.HandoffBytes < 1 || cfg.HandoffBytes > 16<<20 {
		return nil, errors.New("handoff.maxBytes must be positive and within the protocol frame limit")
	}
	if cfg.Backends != nil {
		if cfg.BackendConfigs != nil {
			return nil, errors.New("cannot combine injected registry with backends configuration")
		}
		// An injected registry does not implicitly enable a personal Pi store.
		cfg.AgentDir = ""
		for _, i := range cfg.Backends.Instances() {
			cfg.DefaultBackend = cmp.Or(cfg.DefaultBackend, i.ID)
			if d, ok := i.Driver.(*pi.Driver); ok && d != nil && cfg.AgentDir == "" {
				p := d.Config()
				cfg.AgentDir, cfg.Pi, cfg.PiArgs = p.AgentDir, p.Bin, p.Args
			}
		}
		if _, ok := cfg.Backends.Lookup(cfg.DefaultBackend); cfg.DefaultBackend != "" && !ok {
			return nil, errors.New("defaultBackend: not an enabled instance")
		}
		return cfg.Backends, nil
	}
	// Never fall back to a cwd-relative cache or write into an agent store.
	var usageCacheDir string
	if cfg.StateDir != "" {
		if dir, err := filepath.Abs(cfg.StateDir); err == nil {
			usageCacheDir = filepath.Join(dir, "cache")
		}
	}
	entries := backendEntries(*cfg)
	baseAgent, baseBin := cfg.AgentDir, cfg.Pi
	cfg.AgentDir = ""
	cfg.Pi = ""
	used := map[string]bool{}
	stores := map[string]string{}
	labels := map[string]int{}
	var instances []driver.Instance
	for n, b := range entries {
		loc := fmt.Sprintf("backends[%d]", n)
		if !backendID.MatchString(b.ID) || used[b.ID] {
			return nil, fmt.Errorf("%s.id: invalid or duplicate instance ID", loc)
		}
		used[b.ID] = true
		if b.Driver != "pi" && b.Driver != "codex" {
			return nil, fmt.Errorf("%s.driver: unsupported driver", loc)
		}
		if b.Root != "" && !filepath.IsAbs(b.Root) {
			return nil, fmt.Errorf("%s.root: absolute native directory required", loc)
		}
		if b.Bin != "" && strings.ContainsAny(b.Bin, `/\`) && !filepath.IsAbs(b.Bin) {
			return nil, fmt.Errorf("%s.bin: use an executable name or absolute path", loc)
		}
		if !b.Enabled {
			continue
		}
		cfg.DefaultBackend = cmp.Or(cfg.DefaultBackend, b.ID)
		label := cmp.Or(strings.TrimSpace(b.Name), b.ID)
		labels[label]++
		i := driver.Instance{ID: b.ID, Kind: b.Driver, Label: label, Health: driver.Unavailable}
		bin, root := b.Bin, b.Root
		autoCodex := cfg.BackendConfigs == nil && b.Driver == "codex"
		switch b.Driver {
		case "pi":
			if cfg.PiFlag && baseBin != "" {
				bin = baseBin
			}
			bin = cmp.Or(bin, baseBin, os.Getenv("PI_BIN"), "pi")
			if cfg.AgentDirFlag || root == "" {
				root = baseAgent
			}
			canonical, err := rpc.SessionAgentDir(root)
			if err != nil {
				i.HealthReason = "Pi storage unavailable"
				break
			}
			root = canonical
			d, err := pi.New(pi.Config{
				Bin: bin, AgentDir: root, Args: cfg.PiArgs, FileAliases: cfg.AgentDir == "",
				UsageCacheDir: usageCacheDir, UsageTransport: usageTransport,
			})
			if err != nil {
				i.HealthReason = "Pi storage unavailable"
				break
			}
			i.Driver = d
			i.Capabilities = pi.Capabilities()
			if _, err = exec.LookPath(bin); err != nil {
				i.HealthReason = "Pi executable not available"
			} else {
				i.Health = driver.Ready
			}
			if cfg.AgentDir == "" {
				cfg.AgentDir = root
				cfg.Pi = bin
			}
		case "codex":
			if root == "" {
				root = os.Getenv("CODEX_HOME")
				if root == "" {
					home, err := os.UserHomeDir()
					if err != nil {
						i.HealthReason = "Codex storage unavailable"
						break
					}
					root = filepath.Join(home, ".codex")
				}
			}
			if !filepath.IsAbs(root) {
				if autoCodex {
					continue
				}
				return nil, fmt.Errorf("%s.root: absolute Codex directory required", loc)
			}
			bin = cmp.Or(bin, "codex")
			// Validate the configured path (including symlink ownership) in
			// the native adapter, before canonicalizing for duplicate detection.
			d, err := codex.New(codex.Config{Bin: bin, Home: root})
			if err != nil {
				i.HealthReason = "Codex storage unavailable"
				break
			}
			root, err = filepath.EvalSymlinks(root)
			if err != nil {
				i.HealthReason = "Codex storage unavailable"
				break
			}
			if _, err := exec.LookPath(bin); err != nil {
				i.HealthReason = "Codex executable not available"
				break
			}
			i.Driver, i.Health = d, driver.Ready
			i.Capabilities = codex.Capabilities()
		}
		if autoCodex && (i.Health != driver.Ready || stores[root] != "") {
			continue
		}
		if prev, ok := stores[root]; root != "" && ok {
			return nil, fmt.Errorf("%s.root: native store already assigned to %q", loc, prev)
		}
		stores[root] = b.ID
		instances = append(instances, i)
	}
	validDefault := cfg.DefaultBackend == ""
	for n, i := range instances {
		if labels[i.Label] > 1 {
			instances[n].Label = fmt.Sprintf("%s (%s)", i.Label, i.ID)
		}
		validDefault = validDefault || i.ID == cfg.DefaultBackend
	}
	if !validDefault {
		return nil, errors.New("defaultBackend: not an enabled instance")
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
		if d, ok := i.Driver.(*pi.Driver); ok && b.Available {
			// Pi can create a missing agent directory on first use. An
			// existing non-directory, however, cannot serve as its store.
			info, err := os.Lstat(d.Config().AgentDir)
			switch {
			case errors.Is(err, os.ErrNotExist):
				b.Reason = "Pi agent directory not created yet"
			case err != nil || !info.IsDir():
				b.Available, b.Reason = false, "Pi storage unavailable"
			}
		}
		checks = append(checks, b)
	}
	return cfg.DefaultBackend, checks, nil
}

// PiAgentDir is the primary Pi store advertised in private discovery.
// No enabled Pi means no Pi path, even when PI_CODING_AGENT_DIR is set.
func (s *Server) PiAgentDir() string { return s.cfg.AgentDir }
