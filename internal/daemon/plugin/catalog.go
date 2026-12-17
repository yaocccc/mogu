package plugin

import (
	"crypto/sha256"
	"errors"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Info separates the saved preference from the live VM and source. A readable
// source need not compile: listing never executes or validates Lua.
type Info struct {
	ToolViews                            []string // driver:tool declarations from the running VM only
	ToolViewRPCs                         []string // unique subsession RPC methods of those declarations
	ID, Name, Description, DescriptionZh string
	Enabled, Active, Available           bool
	// Usage marks a plugin that consumes usage data: a standalone "@usage"
	// tag in its source header, or a live VM subscribed to usage.
	Usage                        bool
	Version, ActiveVersion       string
	SourceChanged, ConfigChanged bool
	LoadError                    string
}

var validVersion = regexp.MustCompile(`^[0-9][0-9A-Za-z.+_-]{0,47}$`)

// Keep Lua diagnostics, private paths, config values and fingerprints local.
func loadProblem(err error) string {
	switch {
	case errors.Is(err, invalidSource):
		return "source"
	case errors.Is(err, errPluginConfig):
		return "config"
	case errors.Is(err, errCompile):
		return "compile"
	case errors.Is(err, errSetup):
		return "setup"
	default:
		return "load"
	}
}

// Limit both directory traversal and total source bytes read. Configured and
// active IDs are always included, even if absent from the directory batch.
const maxDiscoveryEntries = 256

// List includes safe local entry points plus configured or live IDs without a usable source.
func (m *Manager) List(configured []string) ([]Info, error) {
	if err := ValidateIDs(configured); err != nil {
		return nil, err
	}
	ids := make(map[string]Info)
	for _, id := range configured {
		ids[id] = Info{Enabled: true}
	}
	// The metadata, subscriptions and digests are immutable after setup.
	// Never hold the registry lock across filesystem reads or inspect Lua here.
	m.mu.RLock()
	active, failures := m.active, m.failures
	m.mu.RUnlock()
	for id, p := range active {
		info := ids[id]
		info.Active = true
		info.ActiveVersion = p.meta.Version
		info.ToolViews = slices.Clone(p.meta.ToolViews)
		info.ToolViewRPCs = slices.Clone(p.meta.ToolViewRPCs)
		info.Usage = p.sources&usageSource != 0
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
		entries, err := dir.ReadDir(maxDiscoveryEntries)
		dir.Close()
		if err != nil && err != io.EOF {
			return nil, errors.New("cannot list plugin directory")
		}
		for _, e := range entries {
			id, file := strings.CutSuffix(e.Name(), ".lua")
			if (!file && !e.IsDir()) || !validID.MatchString(id) {
				continue
			}
			if _, ok := ids[id]; !ok {
				ids[id] = Info{}
			}
		}
	}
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
				info.metadata(src)
				info.SourceChanged = p != nil && p.scriptHash != sha256.Sum256(src)
				if p != nil && !info.SourceChanged && info.Version == "" {
					info.Version = info.ActiveVersion
				}
			}
		}
		if p != nil {
			info.ConfigChanged = configErr != nil || p.groupHash != configHash(cfg[id])
			// Never advertise an untried file's commands as the running plugin.
			if info.SourceChanged || !info.Available {
				info.Name = id
				if p.meta.Name != "" {
					info.Name = p.meta.Name
				}
				info.Description, info.DescriptionZh = p.meta.Description, p.meta.DescriptionZh
				info.Usage = p.meta.Usage || p.sources&usageSource != 0
			}
		}
		if info.Available || info.Enabled || info.Active {
			list = append(list, info)
		}
	}
	return list, nil
}

// Only standalone tags in the initial line comments count. Ignore malformed
// values rather than displaying partial escapes, invalid UTF-8 or bidi marks.
func (info *Info) metadata(src []byte) {
	for raw := range strings.SplitSeq(string(src), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		comment, ok := strings.CutPrefix(line, "--")
		if !ok || strings.HasPrefix(comment, "[") {
			break
		}
		comment = strings.TrimSpace(comment)
		if comment == "@usage" {
			info.Usage = true
			continue
		}
		i := strings.IndexAny(comment, " \t")
		if i < 0 {
			continue
		}
		value := strings.TrimSpace(comment[i:])
		if value == "" || !validText(value, 512) || strings.IndexFunc(value, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			continue
		}
		switch comment[:i] {
		case "@version":
			if validVersion.MatchString(value) {
				info.Version = value
			}
		case "@name":
			if len(value) <= 96 {
				info.Name = value
			}
		case "@description":
			info.Description = value
		case "@descriptionZh":
			info.DescriptionZh = value
		}
	}
}
