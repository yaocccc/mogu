package pi

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/sessionview"
	shared "github.com/yaocccc/mogu/internal/daemon/session"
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
	ID            string `json:"id"`
	Name          string `json:"name"`
	ContextWindow int    `json:"contextWindow"`
	ThinkingCapabilities
	Input []string `json:"input"`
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
	models                                         []view.ModelInfo
	catalog                                        map[[2]string]catalogModel
}

// ReadPreviewConfig merges the agent and project settings (project wins), the
// custom model registry and the optional local model snapshot.
func ReadPreviewConfig(agentDir, cwd string) PreviewConfig {
	var c PreviewConfig
	c.enabled = readSettings(agentDir, cwd, &c)
	var registry struct{ Providers map[string]previewProvider }
	raw, err := readLimited(agentDir, "models.json")
	if err == nil && json.Unmarshal(raw, &registry) == nil {
		c.providers = registry.Providers
	}
	c.readCatalog(agentDir)
	return c
}

// Apply the project settings last. Only the model scope is needed by a
// live catalog. A malformed file is skipped as a whole.
func readSettings(agentDir, cwd string, config *PreviewConfig) (enabled []string) {
	paths := [][2]string{{agentDir, "settings.json"}}
	if filepath.IsAbs(cwd) {
		paths = append(paths, [2]string{cwd, filepath.Join(".pi", "settings.json")})
	}
	for _, path := range paths {
		raw, err := readLimited(path[0], path[1])
		var fields map[string]json.RawMessage
		if err != nil || json.Unmarshal(raw, &fields) != nil {
			continue
		}
		if config != nil {
			read := func(key string, dst any) {
				if value, ok := fields[key]; ok {
					_ = json.Unmarshal(value, dst)
				}
			}
			read("defaultProvider", &config.defaultProvider)
			read("defaultModel", &config.defaultModel)
			read("defaultThinkingLevel", &config.defaultThinking)
			read("modelThinkingLevels", &config.modelThinking)
		}
		var patterns []string
		if value, ok := fields["enabledModels"]; ok && json.Unmarshal(value, &patterns) == nil {
			enabled = patterns
		}
	}
	return enabled
}

// EnabledModels returns the effective patterns. Nil means unscoped.
func EnabledModels(agentDir, cwd string) []string { return readSettings(agentDir, cwd, nil) }

// readCatalog mirrors pi-goui readFooterCatalog: models-store.json plus the
// custom registry, keyed by provider and id. Rows are hints, not availability.
func (c *PreviewConfig) readCatalog(agentDir string) {
	entries := map[[2]string]catalogModel{}
	add := func(provider string, m catalogModel, custom bool) {
		if provider == "" || m.ID == "" {
			return
		}
		key := [2]string{provider, m.ID}
		merged := entries[key]
		merged.ID = m.ID
		merged.Name = cmp.Or(m.Name, merged.Name)
		if m.ContextWindow > 0 {
			merged.ContextWindow = m.ContextWindow
		}
		if m.Input != nil {
			merged.Input = m.Input
		}
		// A custom definition replaces the base model (reasoning defaults
		// to false). A modelOverride only replaces the fields it names.
		if custom {
			merged.ThinkingCapabilities = ThinkingCapabilities{Reasoning: new(bool)}
		}
		if m.Reasoning != nil {
			merged.Reasoning = m.Reasoning
		}
		if m.ThinkingLevelMap != nil {
			if merged.ThinkingLevelMap == nil {
				merged.ThinkingLevelMap = map[string]json.RawMessage{}
			}
			maps.Copy(merged.ThinkingLevelMap, m.ThinkingLevelMap)
		}
		entries[key] = merged
	}
	if raw, err := readLimited(agentDir, "models-store.json"); err == nil {
		var snapshot map[string]struct{ Models []catalogModel }
		if json.Unmarshal(raw, &snapshot) == nil {
			for provider, data := range snapshot {
				for _, m := range data.Models {
					add(provider, m, false)
				}
			}
		}
	}
	for provider, data := range c.providers {
		for _, m := range data.Models {
			add(provider, m, true)
		}
		for id, m := range data.ModelOverrides {
			m.ID = id
			add(provider, m, false)
		}
	}
	// The snapshot can lag Pi's built-in registry. Keep an explicit default
	// in partial catalogs too, before enabledModels filters the candidates.
	// An empty catalog still uses Result's current-model fallback.
	if len(entries) > 0 {
		add(c.defaultProvider, catalogModel{ID: c.defaultModel}, false)
	}
	c.catalog = entries
	for key, m := range entries {
		c.models = append(c.models, view.ModelInfo{ID: m.ID, Name: m.Name, Provider: key[0], ContextWindow: m.ContextWindow})
	}
	slices.SortFunc(c.models, func(a, b view.ModelInfo) int {
		return cmp.Or(strings.Compare(a.ID, b.ID), strings.Compare(a.Provider, b.Provider))
	})
}

// The span reader retains explicit settings, not the fallback model from
// assistant usage. Collect display hints in the same authenticated read and
// consult only records on the selected branch, never the last physical reply.
type assistantModels map[string]struct{ provider, id string }

func (m assistantModels) capture(id string, raw []byte) error {
	var e struct {
		Type    string
		Message struct{ Role, Model, Provider string }
	}
	if json.Unmarshal(raw, &e) == nil && e.Type == "message" && e.Message.Role == "assistant" &&
		e.Message.Model != "" && e.Message.Provider != "" {
		m[id] = struct{ provider, id string }{e.Message.Provider, e.Message.Model}
	}
	return nil // Missing or malformed hints cannot invalidate history.
}

func (m assistantModels) apply(span *shared.ProjectedSpan, config PreviewConfig) {
	st := session.State{Model: span.Model, Thinking: span.Thinking, Stats: span.Stats}
	if st.Model.ID == "" && st.Model.Provider == "" {
		for _, record := range slices.Backward(span.History.Records) {
			if hint, ok := m[record.ID]; ok {
				st.Model.Provider, st.Model.ID = hint.provider, hint.id
				break
			}
		}
	}
	config.Apply(&st)
	span.Model, span.Thinking, span.Stats = st.Model, st.Thinking, st.Stats
}

// apply fills what history or a new session leaves unknown, like pi-goui
// previewModelConfig.apply. Values Pi would resolve itself stay unknown.
func (c PreviewConfig) Apply(s *session.State) {
	model := s.Model
	if model.ID == "" && model.Provider == "" {
		model.ID, model.Provider = c.defaultModel, c.defaultProvider
	}
	if s.Thinking == "" {
		s.Thinking = cmp.Or(c.modelThinking[model.Provider+"/"+model.ID], c.defaultThinking)
	}
	if model.ID != "" && model.Provider != "" {
		provider := c.providers[model.Provider]
		merge := func(m catalogModel) {
			model.Name = cmp.Or(m.Name, model.Name)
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
		pattern = strings.ToLower(pattern)
		for _, model := range models {
			full := model.Provider + "/" + model.ID
			a, _ := filepath.Match(pattern, strings.ToLower(full))
			b, _ := filepath.Match(pattern, strings.ToLower(model.ID))
			if (a || b) && !seen[full] {
				filtered = append(filtered, model)
				seen[full] = true
			}
		}
	}
	return filtered
}

// ThinkingCapabilities is the thinking metadata shared by Pi's local
// catalog and get_available_models. Recorded choices are not capabilities.
type ThinkingCapabilities struct {
	Reasoning        *bool                      `json:"reasoning"`
	ThinkingLevelMap map[string]json.RawMessage `json:"thinkingLevelMap"`
}

// SupportedThinkingLevels follows pi-ai's getSupportedThinkingLevels.
// For incomplete snapshots or older RPCs without reasoning, only advertise
// explicitly mapped levels; an unknown model has no inferred choices.
func (m ThinkingCapabilities) SupportedThinkingLevels() []string {
	if m.Reasoning != nil && !*m.Reasoning {
		return []string{"off"}
	}
	var levels []string
	for _, level := range []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"} {
		mapped, ok := m.ThinkingLevelMap[level]
		if bytes.Equal(mapped, []byte("null")) {
			continue
		}
		if !ok && (m.Reasoning == nil || level == "xhigh" || level == "max") {
			continue
		}
		levels = append(levels, level)
	}
	return levels
}

func (c PreviewConfig) Result(s *session.State) proto.ModelsPreviewResult {
	current := s.Model
	out := proto.ModelsPreviewResult{Current: current, Thinking: s.Thinking, Models: []proto.ModelPreview{}}
	var models []view.ModelInfo
	known := current.ID != "" && current.Provider != ""
	switch {
	case len(c.enabled) > 0 && len(c.models) > 0:
		// A local registry is not an availability list: only an explicit
		// scope lists other models before Pi can answer.
		models = ConfiguredModels(c.models, c.enabled)
	case known:
		models = []view.ModelInfo{current}
		if len(c.enabled) > 0 {
			models = ConfiguredModels(models, c.enabled)
		}
	}
	preview := func(m view.ModelInfo) proto.ModelPreview {
		if m.ID == current.ID && m.Provider == current.Provider {
			m.Name = cmp.Or(m.Name, current.Name)
			m.ContextWindow = cmp.Or(m.ContextWindow, current.ContextWindow)
		}
		return proto.ModelPreview{ModelInfo: m, Levels: c.catalog[[2]string{m.Provider, m.ID}].SupportedThinkingLevels()}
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

// PreviewCWD returns the local display hints without starting Pi.
func (d *Driver) PreviewCWD(cwd string) proto.ModelsPreviewResult {
	p, _ := ReadPreviewConfig(d.cfg.AgentDir, cwd).routePreview()
	return p
}

// PreviewFile reads the model and thinking level recorded in a session file
// and completes them with the display hints. It never starts Pi.
func (d *Driver) PreviewFile(file string) (proto.ModelsPreviewResult, error) {
	var st session.State
	st.SetExtensionProjection(&sessionview.State{})
	hdr, prepared, err := st.SnapshotPreparation().PrepareFile(file)
	if err != nil {
		return proto.ModelsPreviewResult{}, err
	}
	st.ApplySnapshot(prepared)
	st.ID, st.File, st.Cwd = hdr.ID, file, hdr.Cwd
	c := ReadPreviewConfig(d.cfg.AgentDir, st.Cwd)
	c.Apply(&st)
	return c.Result(&st), nil
}
