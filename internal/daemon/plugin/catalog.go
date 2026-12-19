package plugin

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"time"
)

// Info separates the saved preference from the live VM and source. A readable
// source need not compile: listing never invokes lifecycle callbacks.
type Info struct {
	ToolViews                            []string // driver:tool declarations from the running VM only
	ToolViewRPCs                         []string // unique subsession RPC methods of those declarations
	ID, Name, Description, DescriptionZh string
	Enabled, Active, Available           bool
	// Always false; retained for struct conversion to proto.PluginInfo.
	Usage                        bool
	Version, ActiveVersion       string
	SourceChanged, ConfigChanged bool
	LoadError                    string
}

// Keep Lua diagnostics, private paths, config values and fingerprints local.
func loadProblem(err error) string {
	switch {
	case errors.Is(err, invalidSource):
		return "source"
	case errors.Is(err, errPluginConfig):
		return "config"
	case errors.Is(err, errCompile):
		return "compile"
	case errors.Is(err, errOnLoad):
		return "setup" // existing wire code for initialization failure
	default:
		return "load"
	}
}

// Limit both directory traversal and total source bytes read. Configured and
// active IDs are always included, even if absent from the directory batch.
const maxDiscoveryEntries = 256

// List includes safe local entry points plus configured or live IDs without a usable source.
func (m *Manager) List(configured []string) ([]Info, error) {
	return m.ListExcept(configured, nil)
}

// ListExcept skips host-reserved IDs before discovery accounting or source reads.
func (m *Manager) ListExcept(configured []string, reserved func(string) bool) ([]Info, error) {
	if err := ValidateIDs(configured); err != nil {
		return nil, err
	}
	ids := make(map[string]Info)
	for _, id := range configured {
		if reserved == nil || !reserved(id) {
			ids[id] = Info{Enabled: true}
		}
	}
	// The published maps, metadata and digests are immutable. Never hold
	// the registry lock across filesystem reads or metadata evaluation.
	m.mu.RLock()
	active, failures := m.active, m.failures
	m.mu.RUnlock()
	for id, p := range active {
		if reserved != nil && reserved(id) {
			continue
		}
		info := ids[id]
		info.Active = true
		info.ActiveVersion = p.meta.Version
		info.ToolViews = slices.Clone(p.meta.ToolViews)
		info.ToolViewRPCs = slices.Clone(p.meta.ToolViewRPCs)
		ids[id] = info
	}
	var cfg pluginConfig
	var configErr error
	if len(active) > 0 {
		cfg, configErr = readConfig(m.dir)
	}
	// A missing or unsafe directory still permits disabling a saved plugin.
	root, err := pluginRoot(m.dir)
	if err == nil {
		defer root.Close()
		dir, err := root.Open(".")
		if err != nil {
			return nil, errors.New("cannot list plugin directory")
		}
		defer dir.Close()
		for remaining := maxDiscoveryEntries; remaining > 0; {
			entries, err := dir.ReadDir(remaining)
			if err != nil && err != io.EOF {
				return nil, errors.New("cannot list plugin directory")
			}
			for _, e := range entries {
				id, file := strings.CutSuffix(e.Name(), ".lua")
				if reserved != nil && reserved(id) {
					continue
				}
				remaining--
				if (!file && !e.IsDir()) || !validID.MatchString(id) {
					continue
				}
				if _, ok := ids[id]; !ok {
					ids[id] = Info{}
				}
			}
			if err == io.EOF {
				break
			}
		}
	}
	// Bound cumulative work across the directory as well as each chunk.
	// A late entry stays discoverable even if its metadata must be omitted.
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	list := make([]Info, 0, len(ids))
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		info := ids[id]
		info.ID, info.Name = id, id
		p := active[id]
		if info.Enabled || info.Active {
			info.LoadError = failures[id]
		}
		if root != nil {
			if src, err := readSource(root, id); err == nil {
				info.Available = true
				info.SourceChanged = p != nil && p.scriptHash != sha256.Sum256(src)
				if p != nil && !info.SourceChanged {
					info.Version = info.ActiveVersion
				} else if ctx.Err() == nil {
					meta := catalogMetadata(ctx, id, src)
					info.Version = meta.Version
					if p == nil && meta.Name != "" {
						info.Name, info.Description, info.DescriptionZh = meta.Name, meta.Description, meta.DescriptionZh
					}
				}
			}
		}
		if p != nil {
			info.ConfigChanged = configErr != nil || p.groupHash != configHash(cfg[id])
			// Never advertise an untried file's commands as the running plugin.
			info.Name, info.Description, info.DescriptionZh = p.meta.Name, p.meta.Description, p.meta.DescriptionZh
		}
		if info.Available || info.Enabled || info.Active {
			list = append(list, info)
		}
	}
	return list, nil
}
