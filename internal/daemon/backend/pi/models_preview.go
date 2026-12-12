package pi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/extensions/sessionview"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// Display hints for drafts and cold sessions, ported from pi-goui
// (ui/preview_metadata.go, ui/footer_catalog.go, ui/keys.go configuredModels).
// Only named display fields are decoded. Credentials, headers, commands and
// base URLs are never read into the result, and no Pi process is started.

const previewFileLimit = 4 << 20

// Keep reads inside the configured agent or project. Project-controlled links
// (including .pi itself) are not preview sources. Inspect the descriptor too.
func readLimited(dir, local string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for p := filepath.Dir(local); p != "."; p = filepath.Dir(p) {
		st, err := root.Lstat(p)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			return nil, errors.New("invalid preview directory")
		}
	}
	before, err := root.Lstat(local)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errors.New("invalid preview source")
	}
	f, err := root.Open(local)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !os.SameFile(st, before) || !st.Mode().IsRegular() || st.Size() > previewFileLimit {
		return nil, errors.New("unreadable preview source")
	}
	raw, err := io.ReadAll(io.LimitReader(f, previewFileLimit+1))
	if err != nil || len(raw) > previewFileLimit {
		return nil, errors.New("unreadable preview source")
	}
	return raw, nil
}

type catalogModel struct {
	ID               string                     `json:"id"`
	Name             string                     `json:"name"`
	ContextWindow    int                        `json:"contextWindow"`
	ThinkingLevelMap map[string]json.RawMessage `json:"thinkingLevelMap"`
	Input            []string                   `json:"input"`
}

type previewProvider struct {
	Models         []catalogModel          `json:"models"`
	ModelOverrides map[string]catalogModel `json:"modelOverrides"`
}

type PreviewConfig struct {
	defaultProvider, defaultModel, defaultThinking string
	modelThinking                                  map[string]string
	enabled                                        []string // enabledModels patterns; nil = unscoped
	providers                                      map[string]previewProvider
	valid                                          bool // models.json absent or parsed
	models                                         []view.ModelInfo
	levels                                         map[[2]string]map[string]json.RawMessage
	images                                         map[[2]string]bool
}

// ReadPreviewConfig merges the agent and project settings (project wins), the
// custom model registry and the optional local model snapshot.
func ReadPreviewConfig(agentDir, cwd string) PreviewConfig {
	var c PreviewConfig
	for _, fields := range settingsFiles(agentDir, cwd) {
		for key, value := range fields {
			switch key {
			case "defaultProvider":
				_ = json.Unmarshal(value, &c.defaultProvider)
			case "defaultModel":
				_ = json.Unmarshal(value, &c.defaultModel)
			case "defaultThinkingLevel":
				_ = json.Unmarshal(value, &c.defaultThinking)
			case "modelThinkingLevels":
				_ = json.Unmarshal(value, &c.modelThinking)
			case "enabledModels":
				var patterns []string
				if json.Unmarshal(value, &patterns) == nil {
					c.enabled = patterns
				}
			}
		}
	}
	var registry struct{ Providers map[string]previewProvider }
	raw, err := readLimited(agentDir, "models.json")
	c.valid = errors.Is(err, os.ErrNotExist) || (err == nil && strings.TrimSpace(string(raw)) != "null" && json.Unmarshal(raw, &registry) == nil)
	if c.valid {
		c.providers = registry.Providers
	}
	c.readCatalog(agentDir)
	return c
}

// settingsFiles decodes the agent and project settings (project last); a
// malformed file is skipped as a whole, never partly applied.
func settingsFiles(agentDir, cwd string) []map[string]json.RawMessage {
	paths := [][2]string{{agentDir, "settings.json"}}
	if filepath.IsAbs(cwd) {
		paths = append(paths, [2]string{cwd, filepath.Join(".pi", "settings.json")})
	}
	var out []map[string]json.RawMessage
	for _, path := range paths {
		raw, err := readLimited(path[0], path[1])
		if err != nil {
			continue
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) == nil {
			out = append(out, fields)
		}
	}
	return out
}

// enabledModels returns the effective enabledModels patterns; nil = unscoped.
func EnabledModels(agentDir, cwd string) []string {
	var enabled []string
	for _, fields := range settingsFiles(agentDir, cwd) {
		var patterns []string
		if value, ok := fields["enabledModels"]; ok && json.Unmarshal(value, &patterns) == nil {
			enabled = patterns
		}
	}
	return enabled
}

// readCatalog mirrors pi-goui readFooterCatalog: models-store.json plus the
// custom registry, keyed by provider and id. Rows are hints, not availability.
func (c *PreviewConfig) readCatalog(agentDir string) {
	entries := map[[2]string]catalogModel{}
	add := func(provider string, m catalogModel) {
		if provider == "" || m.ID == "" {
			return
		}
		key := [2]string{provider, m.ID}
		merged := entries[key]
		merged.ID = m.ID
		if m.Name != "" {
			merged.Name = m.Name
		}
		if m.ContextWindow > 0 {
			merged.ContextWindow = m.ContextWindow
		}
		if m.Input != nil {
			merged.Input = m.Input
		}
		if m.ThinkingLevelMap != nil {
			if merged.ThinkingLevelMap == nil {
				merged.ThinkingLevelMap = map[string]json.RawMessage{}
			}
			for level, v := range m.ThinkingLevelMap {
				merged.ThinkingLevelMap[level] = v
			}
		}
		entries[key] = merged
	}
	if raw, err := readLimited(agentDir, "models-store.json"); err == nil {
		var snapshot map[string]struct{ Models []catalogModel }
		if json.Unmarshal(raw, &snapshot) == nil {
			for provider, data := range snapshot {
				for _, m := range data.Models {
					add(provider, m)
				}
			}
		}
	}
	for provider, data := range c.providers {
		for _, m := range data.Models {
			add(provider, m)
		}
		for id, m := range data.ModelOverrides {
			m.ID = id
			add(provider, m)
		}
	}
	// The snapshot can lag Pi's built-in registry. Keep an explicit default
	// in partial catalogs too, before enabledModels filters the candidates.
	// An empty catalog still uses Result's current-model fallback.
	if len(entries) > 0 {
		add(c.defaultProvider, catalogModel{ID: c.defaultModel})
	}
	c.levels = map[[2]string]map[string]json.RawMessage{}
	c.images = map[[2]string]bool{}
	for key, m := range entries {
		c.models = append(c.models, view.ModelInfo{ID: m.ID, Name: m.Name, Provider: key[0], ContextWindow: m.ContextWindow})
		c.levels[key] = m.ThinkingLevelMap
		if m.Input != nil {
			c.images[key] = slices.Contains(m.Input, "image")
		}
	}
	sort.Slice(c.models, func(i, j int) bool {
		if c.models[i].ID == c.models[j].ID {
			return c.models[i].Provider < c.models[j].Provider
		}
		return c.models[i].ID < c.models[j].ID
	})
}

// apply fills what history or a new session leaves unknown, like pi-goui
// previewModelConfig.apply. Values Pi would resolve itself stay unknown.
func (c PreviewConfig) Apply(s *session.State) {
	model := s.Model
	if model.ID == "" && model.Provider == "" {
		model.ID, model.Provider = c.defaultModel, c.defaultProvider
	}
	if s.Thinking == "" {
		s.Thinking = c.modelThinking[model.Provider+"/"+model.ID]
		if s.Thinking == "" {
			s.Thinking = c.defaultThinking
		}
	}
	model.BaseURL = "" // not a display hint; may carry credentials
	if c.valid && model.ID != "" && model.Provider != "" {
		provider := c.providers[model.Provider]
		merge := func(m catalogModel) {
			if m.Name != "" {
				model.Name = m.Name
			}
			if m.ContextWindow > 0 {
				model.ContextWindow = m.ContextWindow
			}
		}
		for _, m := range provider.Models {
			if m.ID == model.ID {
				merge(m)
				break
			}
		}
		merge(provider.ModelOverrides[model.ID])
	}
	s.Model = model
	s.Stats.ContextWindow = model.ContextWindow
	s.Stats.ContextPercent = nil
	if s.Stats.ContextTokens != nil && model.ContextWindow > 0 {
		percent := float64(*s.Stats.ContextTokens) * 100 / float64(model.ContextWindow)
		s.Stats.ContextPercent = &percent
	}
}

// configuredModels filters by enabledModels patterns (pi-goui keys.go).
func ConfiguredModels(models []view.ModelInfo, patterns []string) []view.ModelInfo {
	var filtered []view.ModelInfo
	seen := map[string]bool{}
	for _, pattern := range patterns {
		if j := strings.LastIndex(pattern, ":"); j >= 0 {
			pattern = pattern[:j]
		}
		for _, model := range models {
			full := model.Provider + "/" + model.ID
			a, _ := filepath.Match(strings.ToLower(pattern), strings.ToLower(full))
			b, _ := filepath.Match(strings.ToLower(pattern), strings.ToLower(model.ID))
			if (a || b) && !seen[full] {
				filtered = append(filtered, model)
				seen[full] = true
			}
		}
	}
	return filtered
}

var standardLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh"}

// levelsOf lists explicitly named levels (and current, if given) in pi-goui's
// order: standard levels first, then unknown ones alphabetically.
func (c PreviewConfig) levelsOf(m view.ModelInfo, current string) []string {
	var levels []string
	for level, v := range c.levels[[2]string{m.Provider, m.ID}] {
		if level != "" && level != current && !bytes.Equal(v, []byte("null")) {
			levels = append(levels, level)
		}
	}
	if current != "" {
		levels = append(levels, current)
	}
	rank := func(level string) int {
		if i := slices.Index(standardLevels, level); i >= 0 {
			return i
		}
		return len(standardLevels)
	}
	slices.SortFunc(levels, func(a, b string) int {
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	return levels
}

func (c PreviewConfig) Result(s *session.State) proto.ModelsPreviewResult {
	current := view.ModelInfo(s.Model)
	out := proto.ModelsPreviewResult{Current: current, Thinking: s.Thinking, Models: []proto.ModelPreview{}}
	var models []view.ModelInfo
	known := current.ID != "" && current.Provider != ""
	switch {
	case len(c.enabled) > 0 && len(c.models) > 0:
		// A local registry is not an availability list: only an explicit
		// scope lists other models before Pi can answer.
		models = ConfiguredModels(c.models, c.enabled)
	case known:
		models = ConfiguredModels([]view.ModelInfo{current}, c.enabled)
		if len(c.enabled) == 0 {
			models = []view.ModelInfo{current}
		}
	}
	preview := func(m view.ModelInfo) proto.ModelPreview {
		level := ""
		if m.ID == current.ID && m.Provider == current.Provider {
			level = s.Thinking
			if m.Name == "" {
				m.Name = current.Name
			}
			if m.ContextWindow == 0 {
				m.ContextWindow = current.ContextWindow
			}
		}
		return proto.ModelPreview{ModelInfo: m, Levels: c.levelsOf(m, level)}
	}
	for _, m := range models {
		out.Models = append(out.Models, preview(m))
	}
	// The whole local catalog backs pi-goui's "all models" view (Tab).
	for _, m := range c.models {
		out.Available = append(out.Available, preview(m))
	}
	return out
}

// previewFile reads the model and thinking level recorded in a session file
// and completes them with the display hints. It never starts Pi.
func PreviewFile(agentDir, file string) (session.State, PreviewConfig, error) {
	var st session.State
	st.SetExtensionProjection(&sessionview.State{})
	hdr, prepared, err := st.SnapshotPreparation().PrepareFile(file)
	if err != nil {
		return st, PreviewConfig{}, err
	}
	st.ApplySnapshot(prepared)
	st.ID, st.File, st.Cwd = hdr.ID, file, hdr.Cwd
	c := ReadPreviewConfig(agentDir, st.Cwd)
	c.Apply(&st)
	return st, c, nil
}
