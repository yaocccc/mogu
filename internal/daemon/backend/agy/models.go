package agy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy/store"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const (
	providerName        = "antigravity"
	modelsCacheTTL      = 15 * time.Second
	maxModelsOutputSize = 4 << 20
)

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	rem := l.max - l.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			l.buf.Write(p[:rem])
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}

var thoughtOrder = []string{"none", "low", "medium", "high", "xhigh", "max"}

var thoughtNameSuffixes = map[string]string{
	"none":   "none",
	"low":    "low",
	"medium": "medium",
	"high":   "high",
	"xhigh":  "xhigh",
	"extra":  "xhigh",
	"max":    "max",
}

func canonicalThoughtOrder(levels []string) []string {
	if len(levels) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var ordered []string
	for _, lv := range thoughtOrder {
		if slices.Contains(levels, lv) && !seen[lv] {
			seen[lv] = true
			ordered = append(ordered, lv)
		}
	}
	for _, lv := range levels {
		if lv != "" && !seen[lv] {
			seen[lv] = true
			ordered = append(ordered, lv)
		}
	}
	return ordered
}

// splitEffortModel splits a combined model entry like
// ("gemini-4-neon-high", "Gemini 4 Neon (High)") into ("gemini-4-neon",
// "Gemini 4 Neon", "high") ONLY when both the ID suffix and parenthetical
// display label match a known effort level.
func splitEffortModel(id, name string) (baseID, baseName, level string, matched bool) {
	id = strings.TrimSpace(id)
	name = strings.TrimSpace(name)
	open := strings.LastIndexByte(name, '(')
	if open <= 0 || !strings.HasSuffix(name, ")") {
		return id, name, "", false
	}
	label := strings.ToLower(strings.TrimSpace(name[open+1 : len(name)-1]))
	lv, ok := thoughtNameSuffixes[label]
	if !ok {
		return id, name, "", false
	}
	suffix := "-" + lv
	if !strings.HasSuffix(strings.ToLower(id), suffix) || len(id) <= len(suffix) {
		return id, name, "", false
	}
	return id[:len(id)-len(suffix)], strings.TrimSpace(name[:open]), lv, true
}

// parseModelsOutput parses `agy models` stdout TSV lines into []driver.RouteModel.
func parseModelsOutput(stdout []byte, preferredModel string) ([]driver.RouteModel, error) {
	type entry struct {
		id       string
		name     string
		thinking []string
	}
	var order []string
	byID := map[string]*entry{}
	for _, raw := range strings.Split(string(stdout), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		id, name, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		id = strings.TrimSpace(store.Sanitize(id, 256))
		name = strings.TrimSpace(store.Sanitize(name, 256))
		if id == "" {
			continue
		}
		if name == "" {
			name = id
		}
		baseID, baseName, lv, matched := splitEffortModel(id, name)
		e, exists := byID[baseID]
		if !exists {
			e = &entry{id: baseID, name: baseName}
			byID[baseID] = e
			order = append(order, baseID)
		}
		if matched && !slices.Contains(e.thinking, lv) {
			e.thinking = append(e.thinking, lv)
		}
	}
	if len(order) == 0 {
		return nil, errors.New("agy models returned no models")
	}

	preferred := strings.TrimSpace(preferredModel)
	defaultIdx := -1
	if preferred != "" {
		for i, id := range order {
			e := byID[id]
			if strings.EqualFold(e.id, preferred) || strings.EqualFold(e.name, preferred) {
				defaultIdx = i
				break
			}
		}
	}
	if defaultIdx < 0 {
		defaultIdx = 0
	}

	rows := make([]driver.RouteModel, 0, len(order))
	for i, id := range order {
		e := byID[id]
		rows = append(rows, driver.RouteModel{
			Model: driver.Model{
				Provider: providerName,
				ID:       e.id,
				Name:     e.name,
			},
			Default:  i == defaultIdx,
			Thinking: canonicalThoughtOrder(e.thinking),
		})
	}
	return rows, nil
}

func readPreferredModel(root string) string {
	data, err := store.ReadRegularFile(filepath.Join(root, "settings.json"), 1<<20)
	if err != nil {
		return ""
	}
	var cfg struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return ""
	}
	return strings.TrimSpace(store.Sanitize(cfg.Model, 256))
}

func (d *Driver) runModelsCommand(ctx context.Context) ([]driver.RouteModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := d.store.Scope().Verify(); err != nil {
		return nil, err
	}

	d.modelsMu.Lock()
	if len(d.cachedModels) > 0 && time.Since(d.cachedModelsAt) < modelsCacheTTL {
		out := slices.Clone(d.cachedModels)
		d.modelsMu.Unlock()
		return out, nil
	}
	d.modelsMu.Unlock()

	cmd := exec.CommandContext(ctx, d.bin, "models")
	cmd.Env = d.commandEnv()
	stdout := &limitedBuffer{max: maxModelsOutputSize}
	stderr := &limitedBuffer{max: 64 << 10}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: agy models failed", driver.ErrUnavailable)
	}
	rows, err := parseModelsOutput(stdout.buf.Bytes(), readPreferredModel(d.store.Scope().Root()))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", driver.ErrUnavailable, err)
	}
	d.modelsMu.Lock()
	d.cachedModels = slices.Clone(rows)
	d.cachedModelsAt = time.Now()
	d.modelsMu.Unlock()
	return rows, nil
}

type configOption struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Category     string `json:"category"`
	CurrentValue string `json:"currentValue"`
	Options      []struct {
		Value string `json:"value"`
		Name  string `json:"name"`
	} `json:"options"`
}

type legacyModelEntry struct {
	ModelID string `json:"modelId"`
	Name    string `json:"name"`
}

type configState struct {
	mu            sync.RWMutex
	models        []selectOpt
	currentModel  string
	thoughtLevels []string
	currentThink  string
	perModelThink map[string][]string
	unconfirmed   bool
	appliedSeq    uint64
}

type selectOpt struct {
	value string
	name  string
}

func newConfigState() *configState {
	return &configState{perModelThink: map[string][]string{}, unconfirmed: true}
}

func (cs *configState) invalidate() {
	cs.mu.Lock()
	cs.unconfirmed = true
	cs.mu.Unlock()
}

func (cs *configState) applySessionResult(raw json.RawMessage, seq uint64) {
	var body struct {
		ConfigOptions []configOption `json:"configOptions"`
		Models        *struct {
			AvailableModels []legacyModelEntry `json:"availableModels"`
			CurrentModelID  string             `json:"currentModelId"`
		} `json:"models"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return
	}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if seq > cs.appliedSeq {
		cs.appliedSeq = seq
	}
	if body.Models != nil {
		for _, m := range body.Models.AvailableModels {
			id := strings.TrimSpace(store.Sanitize(m.ModelID, 256))
			name := strings.TrimSpace(store.Sanitize(m.Name, 256))
			baseID, _, lv, ok := splitEffortModel(id, name)
			if ok {
				if !slices.Contains(cs.perModelThink[baseID], lv) {
					cs.perModelThink[baseID] = append(cs.perModelThink[baseID], lv)
				}
			}
		}
		for k, v := range cs.perModelThink {
			cs.perModelThink[k] = canonicalThoughtOrder(v)
		}
	}
	cs.applyOptionsLocked(body.ConfigOptions)
}

func (cs *configState) applyConfigOptions(opts []configOption, seq uint64, requireID string) bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	// Ignore stale async config_option_update notifications superseded by a newer RPC response.
	if requireID == "" && seq > 0 && seq <= cs.appliedSeq {
		return false
	}
	if seq > cs.appliedSeq {
		cs.appliedSeq = seq
	}
	sawModel, sawThought := cs.applyOptionsLocked(opts)
	if (requireID == "model" && (!sawModel || cs.currentModel == "")) ||
		(requireID == "thought_level" && !sawThought) {
		cs.unconfirmed = true
		return false
	}
	return sawModel || sawThought
}

func (cs *configState) applyOptionsLocked(opts []configOption) (sawModel, sawThought bool) {
	if len(opts) == 0 {
		return false, false
	}
	for _, opt := range opts {
		id := strings.TrimSpace(store.Sanitize(opt.ID, 128))
		cat := strings.TrimSpace(store.Sanitize(opt.Category, 128))
		switch {
		case id == "model" || cat == "model":
			sawModel = true
			cs.currentModel = strings.TrimSpace(store.Sanitize(opt.CurrentValue, 256))
			cs.models = make([]selectOpt, 0, len(opt.Options))
			for _, o := range opt.Options {
				v := strings.TrimSpace(store.Sanitize(o.Value, 256))
				if v == "" {
					continue
				}
				n := strings.TrimSpace(store.Sanitize(o.Name, 256))
				if n == "" {
					n = v
				}
				cs.models = append(cs.models, selectOpt{value: v, name: n})
			}
		case id == "thought_level" || cat == "thought_level":
			sawThought = true
			cs.currentThink = strings.TrimSpace(store.Sanitize(opt.CurrentValue, 64))
			levels := make([]string, 0, len(opt.Options))
			for _, o := range opt.Options {
				if v := strings.TrimSpace(store.Sanitize(o.Value, 64)); v != "" {
					levels = append(levels, v)
				}
			}
			cs.thoughtLevels = canonicalThoughtOrder(levels)
		}
	}
	if sawModel && !sawThought && cs.currentModel != "" {
		// Active model offers no thought_level variants.
		cs.thoughtLevels = nil
		cs.currentThink = ""
	}
	if (sawModel || sawThought) && cs.currentModel != "" {
		cs.perModelThink[cs.currentModel] = slices.Clone(cs.thoughtLevels)
	}
	if sawModel && cs.currentModel != "" {
		cs.unconfirmed = false
	}
	return sawModel, sawThought
}

func (cs *configState) current() (modelID, modelName, thinking string, thoughtLevels []string, unconfirmed bool) {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	name := cs.currentModel
	for _, m := range cs.models {
		if m.value == cs.currentModel && m.name != "" {
			name = m.name
			break
		}
	}
	return cs.currentModel, name, cs.currentThink, slices.Clone(cs.thoughtLevels), cs.unconfirmed
}

func (cs *configState) hasModel(id string) bool {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	for _, m := range cs.models {
		if m.value == id {
			return true
		}
	}
	return false
}

func (cs *configState) liveModels() ([]driver.RouteModel, error) {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	if len(cs.models) == 0 {
		return nil, errors.New("agy live configOptions has no models")
	}
	out := make([]driver.RouteModel, 0, len(cs.models))
	for _, m := range cs.models {
		var levels []string
		if m.value == cs.currentModel {
			levels = slices.Clone(cs.thoughtLevels)
		} else if known, ok := cs.perModelThink[m.value]; ok {
			levels = slices.Clone(known)
		}
		out = append(out, driver.RouteModel{
			Model: driver.Model{
				Provider: providerName,
				ID:       m.value,
				Name:     store.Sanitize(m.name, 256),
			},
			Default:  !cs.unconfirmed && m.value == cs.currentModel,
			Thinking: levels,
		})
	}
	return out, nil
}
