package agy

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const (
	DefaultProvider = "antigravity"
	SafeDefaultMode = "default"
)

type SelectOption struct {
	Value       string
	Name        string
	Description string
}

// ConfigSnapshot holds a complete, verified ACP session configOptions state.
// Every ACP config update or set_config_option response replaces the whole set.
type ConfigSnapshot struct {
	HasModel        bool
	CurrentModel    string
	Models          []SelectOption
	HasThinking     bool
	CurrentThinking string
	ThinkingValues  []string
	HasMode         bool
	CurrentMode     string
	ModeValues      []string
}

func (s ConfigSnapshot) Clone() ConfigSnapshot {
	out := s
	out.Models = slices.Clone(s.Models)
	out.ThinkingValues = slices.Clone(s.ThinkingValues)
	out.ModeValues = slices.Clone(s.ModeValues)
	return out
}

func (s ConfigSnapshot) FindModel(id string) (SelectOption, bool) {
	for _, m := range s.Models {
		if m.Value == id {
			return m, true
		}
	}
	return SelectOption{}, false
}

// ParseConfigOptions decodes ACP `configOptions` payloads, supporting both flat
// and grouped `select` options while gracefully ignoring unadvertised `boolean`
// or unknown option types.
func ParseConfigOptions(raw json.RawMessage) (ConfigSnapshot, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return ConfigSnapshot{}, errors.New("missing ACP configOptions")
	}
	var entries []struct {
		ID           string          `json:"id"`
		Name         string          `json:"name"`
		Category     string          `json:"category"`
		Type         string          `json:"type"`
		CurrentValue json.RawMessage `json:"currentValue"`
		Options      json.RawMessage `json:"options"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return ConfigSnapshot{}, ErrProtocol
	}
	var snap ConfigSnapshot
	for _, entry := range entries {
		if entry.Type != "select" {
			// Ignore unadvertised boolean or unknown control types per ACP v1.
			continue
		}
		var current string
		if len(entry.CurrentValue) == 0 || json.Unmarshal(entry.CurrentValue, &current) != nil || current == "" {
			return ConfigSnapshot{}, ErrProtocol
		}
		opts, err := parseSelectOptions(entry.Options)
		if err != nil || len(opts) == 0 {
			return ConfigSnapshot{}, ErrProtocol
		}
		values := make([]string, len(opts))
		for i, o := range opts {
			values[i] = o.Value
		}
		if !slices.Contains(values, current) {
			return ConfigSnapshot{}, ErrProtocol
		}
		switch {
		case !snap.HasModel && (entry.ID == "model" || entry.Category == "model"):
			snap.HasModel = true
			snap.CurrentModel = current
			snap.Models = opts
		case !snap.HasThinking && (entry.ID == "thought_level" || entry.Category == "thought_level"):
			snap.HasThinking = true
			snap.CurrentThinking = current
			snap.ThinkingValues = values
		case !snap.HasMode && (entry.ID == "mode" || entry.Category == "mode"):
			snap.HasMode = true
			snap.CurrentMode = current
			snap.ModeValues = values
		}
	}
	if !snap.HasModel {
		return ConfigSnapshot{}, ErrProtocol
	}
	return snap, nil
}

func parseSelectOptions(raw json.RawMessage) ([]SelectOption, error) {
	if len(raw) == 0 {
		return nil, ErrProtocol
	}
	var elems []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &elems); err != nil || len(elems) == 0 {
		return nil, ErrProtocol
	}
	_, firstGroup := elems[0]["group"]
	var out []SelectOption
	seen := make(map[string]bool, len(elems))
	appendOpt := func(m map[string]json.RawMessage) error {
		if _, isGroup := m["group"]; isGroup {
			return ErrProtocol
		}
		var val, name, desc string
		if json.Unmarshal(m["value"], &val) != nil || val == "" || json.Unmarshal(m["name"], &name) != nil || name == "" {
			return ErrProtocol
		}
		if d := m["description"]; len(d) > 0 && string(d) != "null" {
			if json.Unmarshal(d, &desc) != nil {
				return ErrProtocol
			}
		}
		if seen[val] {
			return ErrProtocol
		}
		seen[val] = true
		out = append(out, SelectOption{Value: val, Name: SanitizeTextLimit(name, 1024), Description: SanitizeTextLimit(desc, 4096)})
		return nil
	}
	if !firstGroup {
		for _, el := range elems {
			if err := appendOpt(el); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	for _, grp := range elems {
		var gid, gname string
		var nested []map[string]json.RawMessage
		if json.Unmarshal(grp["group"], &gid) != nil || gid == "" ||
			json.Unmarshal(grp["name"], &gname) != nil || gname == "" ||
			json.Unmarshal(grp["options"], &nested) != nil {
			return nil, ErrProtocol
		}
		for _, el := range nested {
			if err := appendOpt(el); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// RouteModelsFromSnapshot builds selectable Mogu routes from a verified ACP
// configOptions snapshot without suffix-splitting or hardcoded model tables.
// Only models whose dependent `thought_level` options have been attested on
// this session advertise Thinking levels; Images stays false until verified (P4).
func RouteModelsFromSnapshot(snap ConfigSnapshot, knownThinking map[string][]string) ([]driver.RouteModel, error) {
	if !snap.HasModel || len(snap.Models) == 0 {
		return nil, driver.ErrUnavailable
	}
	rows := make([]driver.RouteModel, 0, len(snap.Models))
	for _, m := range snap.Models {
		var thinking []string
		if m.Value == snap.CurrentModel {
			if snap.HasThinking {
				thinking = slices.Clone(snap.ThinkingValues)
			}
		} else if levels, ok := knownThinking[m.Value]; ok {
			thinking = slices.Clone(levels)
		}
		rows = append(rows, driver.RouteModel{
			Model: driver.Model{
				Provider: DefaultProvider,
				ID:       m.Value,
				Name:     m.Name,
			},
			Default:  m.Value == snap.CurrentModel,
			Thinking: thinking,
			Images:   false,
		})
	}
	return rows, nil
}

type Selection struct {
	Provider string
	Model    string
	Thinking string
}

// ConfigController tracks a session's latest ACP ConfigSnapshot across both
// synchronous `session/set_config_option` responses and asynchronous
// `config_option_update` / `current_mode_update` notifications.
type ConfigController struct {
	mu            sync.Mutex
	snap          ConfigSnapshot
	knownThinking map[string][]string
	updates       uint64
}

func NewConfigController(initial ConfigSnapshot) *ConfigController {
	cc := &ConfigController{
		snap:          initial.Clone(),
		knownThinking: make(map[string][]string, 4),
	}
	cc.recordThinkingLocked(initial)
	return cc
}

func (cc *ConfigController) recordThinkingLocked(s ConfigSnapshot) {
	if !s.HasModel || s.CurrentModel == "" {
		return
	}
	if s.HasThinking {
		cc.knownThinking[s.CurrentModel] = slices.Clone(s.ThinkingValues)
	} else {
		cc.knownThinking[s.CurrentModel] = nil
	}
}

func (cc *ConfigController) Snapshot() ConfigSnapshot {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	return cc.snap.Clone()
}

func (cc *ConfigController) RouteModels() ([]driver.RouteModel, error) {
	cc.mu.Lock()
	snap := cc.snap.Clone()
	known := make(map[string][]string, len(cc.knownThinking))
	for k, v := range cc.knownThinking {
		known[k] = slices.Clone(v)
	}
	cc.mu.Unlock()
	return RouteModelsFromSnapshot(snap, known)
}

func (cc *ConfigController) ObserveNotification(snap ConfigSnapshot) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	cc.snap = snap.Clone()
	cc.recordThinkingLocked(snap)
	cc.updates++
}

func (cc *ConfigController) ObserveMode(mode string) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	if cc.snap.HasMode {
		cc.snap.CurrentMode = mode
		cc.updates++
	}
}

// ApplySelection serially applies and verifies mode, model, and dependent
// thinking level on an active ACP session before any prompt is written.
// Any mismatch, silent fallback, or racing push update aborts with
// driver.ErrSettingsUnconfirmed before ConfirmSettings or prompt delivery.
func (cc *ConfigController) ApplySelection(
	ctx context.Context,
	client *Client,
	sessionID string,
	sel Selection,
	drainThrough func(ctx context.Context, target uint64) error,
	confirm func(ctx context.Context, actualThinking string) error,
) (ConfigSnapshot, error) {
	if sel.Provider != "" && sel.Provider != DefaultProvider {
		return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
	}
	drainCurrent := func() error {
		if drainThrough == nil {
			return nil
		}
		return drainThrough(ctx, client.Received())
	}
	if err := drainCurrent(); err != nil {
		return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
	}

	setOption := func(configID, value string) (ConfigSnapshot, error) {
		var res struct {
			ConfigOptions json.RawMessage `json:"configOptions"`
		}
		_, fence, err := client.CallFence(ctx, "session/set_config_option", map[string]any{
			"sessionId": sessionID,
			"configId":  configID,
			"value":     value,
		}, &res)
		if err != nil {
			return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
		}
		parsed, err := ParseConfigOptions(res.ConfigOptions)
		if err != nil {
			return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
		}
		// Process every notification framed on stdout BEFORE this response so an
		// earlier push update cannot clobber the response's newer snapshot.
		if drainThrough != nil {
			if err := drainThrough(ctx, fence); err != nil {
				return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
			}
		}
		cc.mu.Lock()
		cc.snap = parsed.Clone()
		cc.recordThinkingLocked(parsed)
		cc.mu.Unlock()
		// Now drain any notifications already framed AFTER this response so a
		// contradicting server push is immediately visible to verification.
		if err := drainCurrent(); err != nil {
			return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
		}
		return cc.Snapshot(), nil
	}

	snap := cc.Snapshot()

	// 1. Enforce safe default execution mode; never elevate to accept-edits or auto.
	if snap.HasMode && snap.CurrentMode != SafeDefaultMode {
		if !slices.Contains(snap.ModeValues, SafeDefaultMode) {
			return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
		}
		var err error
		snap, err = setOption("mode", SafeDefaultMode)
		if err != nil || snap.CurrentMode != SafeDefaultMode {
			return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
		}
	}

	// 2. Apply model first so dependent thought_level options refresh cleanly.
	targetModel := snap.CurrentModel
	if sel.Model != "" {
		targetModel = sel.Model
	}
	if _, ok := snap.FindModel(targetModel); !ok {
		return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
	}
	if snap.CurrentModel != targetModel {
		var err error
		snap, err = setOption("model", targetModel)
		if err != nil || snap.CurrentModel != targetModel {
			return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
		}
	}

	// 3. Re-evaluate dependent thought_level options for the active model.
	var actualThinking string
	if !snap.HasThinking {
		if sel.Thinking != "" {
			return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
		}
		actualThinking = ""
	} else {
		targetThinking := snap.CurrentThinking
		if sel.Thinking != "" {
			targetThinking = sel.Thinking
		}
		if !slices.Contains(snap.ThinkingValues, targetThinking) {
			return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
		}
		if sel.Thinking != "" || snap.CurrentThinking != targetThinking {
			var err error
			snap, err = setOption("thought_level", targetThinking)
			if err != nil {
				return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
			}
		}
		actualThinking = targetThinking
	}

	// 4. Final verification against silent fallback or racing config_option_update.
	if err := drainCurrent(); err != nil {
		return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
	}
	final := cc.Snapshot()
	if final.CurrentModel != targetModel {
		return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
	}
	if final.HasThinking {
		if final.CurrentThinking != actualThinking {
			return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
		}
	} else if actualThinking != "" {
		return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
	}
	if final.HasMode && final.CurrentMode != SafeDefaultMode {
		return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
	}

	// 5. Invoke the actor's settings witness only after full native verification.
	if confirm != nil {
		if err := confirm(ctx, actualThinking); err != nil {
			return ConfigSnapshot{}, err
		}
	}
	return final, nil
}
