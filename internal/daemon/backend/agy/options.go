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

// ConfirmedTicket binds a verified settings snapshot to an exact monotonic
// ConfigController version so prompt writes can reject intervening drift.
type ConfirmedTicket struct {
	Version  uint64
	Model    string
	Thinking string
	Mode     string
}

// ConfigController tracks a session's latest ACP ConfigSnapshot across both
// synchronous `session/set_config_option` responses and asynchronous
// `config_option_update` / `current_mode_update` notifications in total
// stdout arrival order, merging full snapshots with partial mode deltas and
// invalidating cached state whenever a written setter lacks a verified reply.
type ConfigController struct {
	mu              sync.Mutex
	snap            ConfigSnapshot
	knownThinking   map[string][]string
	optionsSeq      uint64
	modeSeq         uint64
	optionsDirtySeq uint64
	modeDirtySeq    uint64
	modeObserved    bool
	currentMode     string
	optionsDirty    bool
	modeDirty       bool
	version         uint64
	confirmed       *ConfirmedTicket
}

func NewConfigController(initial ConfigSnapshot) *ConfigController {
	return NewConfigControllerAt(initial, 0)
}

func NewConfigControllerAt(initial ConfigSnapshot, initialSeq uint64) *ConfigController {
	cc := &ConfigController{
		snap:          initial.Clone(),
		knownThinking: make(map[string][]string, 4),
		optionsSeq:    initialSeq,
		version:       1,
	}
	if initial.HasMode {
		cc.modeSeq = initialSeq
		cc.modeObserved = true
		cc.currentMode = initial.CurrentMode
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
	out := cc.snap.Clone()
	if cc.modeObserved {
		out.CurrentMode = cc.currentMode
	}
	return out
}

func (cc *ConfigController) RouteModels() ([]driver.RouteModel, error) {
	cc.mu.Lock()
	if cc.optionsDirty {
		cc.mu.Unlock()
		return nil, driver.ErrUnavailable
	}
	snap := cc.snap.Clone()
	known := make(map[string][]string, len(cc.knownThinking))
	for k, v := range cc.knownThinking {
		known[k] = slices.Clone(v)
	}
	cc.mu.Unlock()
	return RouteModelsFromSnapshot(snap, known)
}

func (cc *ConfigController) canApplyOptionsLocked(seq uint64) bool {
	floor := max(cc.optionsSeq, cc.optionsDirtySeq)
	if seq == 0 {
		return !cc.optionsDirty || floor == 0
	}
	return seq > floor
}

func (cc *ConfigController) canApplyModeLocked(seq uint64) bool {
	floor := max(cc.modeSeq, cc.modeDirtySeq)
	if seq == 0 {
		return !cc.modeDirty || floor == 0
	}
	return seq > floor
}

func (cc *ConfigController) applyFullSnapshotLocked(snap ConfigSnapshot, seq uint64) {
	changed := false
	if cc.canApplyOptionsLocked(seq) {
		cc.snap.HasModel = snap.HasModel
		cc.snap.CurrentModel = snap.CurrentModel
		cc.snap.Models = slices.Clone(snap.Models)
		cc.snap.HasThinking = snap.HasThinking
		cc.snap.CurrentThinking = snap.CurrentThinking
		cc.snap.ThinkingValues = slices.Clone(snap.ThinkingValues)
		cc.snap.HasMode = snap.HasMode
		cc.snap.ModeValues = slices.Clone(snap.ModeValues)
		cc.recordThinkingLocked(snap)
		cc.optionsDirty = false
		if seq > 0 {
			cc.optionsSeq = seq
		}
		changed = true
	}
	if snap.HasMode && cc.canApplyModeLocked(seq) {
		cc.modeObserved = true
		cc.currentMode = snap.CurrentMode
		cc.snap.CurrentMode = snap.CurrentMode
		cc.modeDirty = false
		if seq > 0 {
			cc.modeSeq = seq
		}
		changed = true
	} else if cc.modeObserved {
		cc.snap.CurrentMode = cc.currentMode
	}
	if changed {
		cc.version++
		cc.confirmed = nil
	}
}

func (cc *ConfigController) ObserveNotification(snap ConfigSnapshot) {
	cc.ObserveNotificationAt(snap, 0)
}

func (cc *ConfigController) ObserveNotificationAt(snap ConfigSnapshot, seq uint64) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	cc.applyFullSnapshotLocked(snap, seq)
}

func (cc *ConfigController) ObserveMode(mode string) {
	cc.ObserveModeAt(mode, 0)
}

func (cc *ConfigController) ObserveModeAt(mode string, seq uint64) {
	if mode == "" {
		return
	}
	cc.mu.Lock()
	defer cc.mu.Unlock()
	if !cc.canApplyModeLocked(seq) {
		return
	}
	cc.modeObserved = true
	cc.currentMode = mode
	cc.snap.CurrentMode = mode
	cc.modeDirty = false
	if seq > 0 {
		cc.modeSeq = seq
	}
	cc.version++
	cc.confirmed = nil
}

func (cc *ConfigController) ObserveResponse(snap ConfigSnapshot, meta CallMeta) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	cc.applyFullSnapshotLocked(snap, meta.FrameSeq)
}

func (cc *ConfigController) markDirty(configID string, seqBound uint64) {
	cc.mu.Lock()
	if configID == "mode" {
		cc.modeDirty = true
		if seqBound > cc.modeDirtySeq {
			cc.modeDirtySeq = seqBound
		}
		if seqBound > cc.modeSeq {
			cc.modeSeq = seqBound
		}
	} else {
		cc.optionsDirty = true
		if seqBound > cc.optionsDirtySeq {
			cc.optionsDirtySeq = seqBound
		}
		if seqBound > cc.optionsSeq {
			cc.optionsSeq = seqBound
		}
	}
	cc.version++
	cc.confirmed = nil
	cc.mu.Unlock()
}

func (cc *ConfigController) RevokeConfirmed() {
	cc.mu.Lock()
	cc.confirmed = nil
	cc.mu.Unlock()
}

func (cc *ConfigController) matchesLocked(targetModel, actualThinking string) bool {
	if cc.optionsDirty || cc.modeDirty {
		return false
	}
	if !cc.snap.HasModel || cc.snap.CurrentModel != targetModel {
		return false
	}
	if cc.snap.HasThinking {
		if cc.snap.CurrentThinking != actualThinking {
			return false
		}
	} else if actualThinking != "" {
		return false
	}
	if (cc.snap.HasMode || cc.modeObserved) && cc.currentMode != SafeDefaultMode {
		return false
	}
	return true
}

// VerifyConfirmed re-validates the confirmed version, model, thinking level,
// and safe default mode at the serialized prompt write boundary, revoking any
// stale confirmation immediately on mismatch.
func (cc *ConfigController) VerifyConfirmed(ticket ConfirmedTicket) error {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	if cc.confirmed == nil || *cc.confirmed != ticket || cc.version != ticket.Version || !cc.matchesLocked(ticket.Model, ticket.Thinking) {
		cc.confirmed = nil
		return driver.ErrSettingsUnconfirmed
	}
	return nil
}

// ApplySelection serially applies and verifies mode, model, and dependent
// thinking level on an active ACP session before any prompt is written.
// Any mismatch, silent fallback, unverified setter reply, or racing push update
// revokes confirmation and aborts with driver.ErrSettingsUnconfirmed.
func (cc *ConfigController) ApplySelection(
	ctx context.Context,
	client *Client,
	sessionID string,
	sel Selection,
	drainThrough func(ctx context.Context, target uint64) error,
	confirm func(ctx context.Context, actualThinking string) error,
) (ConfirmedTicket, error) {
	cc.RevokeConfirmed()
	if sel.Provider != "" && sel.Provider != DefaultProvider {
		return ConfirmedTicket{}, driver.ErrSettingsUnconfirmed
	}
	drainCurrent := func() error {
		if drainThrough == nil {
			return nil
		}
		return drainThrough(ctx, client.Received())
	}
	if err := drainCurrent(); err != nil {
		return ConfirmedTicket{}, driver.ErrSettingsUnconfirmed
	}

	cc.mu.Lock()
	dirty := cc.optionsDirty || cc.modeDirty
	cc.mu.Unlock()
	if dirty {
		return ConfirmedTicket{}, driver.ErrSettingsUnconfirmed
	}

	dirtyBound := func(meta CallMeta) uint64 {
		if meta.FrameSeq > 0 {
			return meta.FrameSeq
		}
		if client != nil {
			return client.FrameSeq()
		}
		return 0
	}
	onLateSetter := func(configID string) func(json.RawMessage, CallMeta, error) {
		return func(raw json.RawMessage, lateMeta CallMeta, lateErr error) {
			if lateErr != nil {
				cc.markDirty(configID, lateMeta.FrameSeq)
				return
			}
			var body struct {
				ConfigOptions json.RawMessage `json:"configOptions"`
			}
			if json.Unmarshal(raw, &body) != nil {
				cc.markDirty(configID, lateMeta.FrameSeq)
				return
			}
			parsed, pErr := ParseConfigOptions(body.ConfigOptions)
			if pErr != nil || (configID == "mode" && !parsed.HasMode) {
				cc.markDirty(configID, lateMeta.FrameSeq)
				return
			}
			cc.ObserveResponse(parsed, lateMeta)
		}
	}

	setOption := func(configID, value string) (ConfigSnapshot, error) {
		var res struct {
			ConfigOptions json.RawMessage `json:"configOptions"`
		}
		status, meta, err := client.CallStatusFenceLate(ctx, "session/set_config_option", map[string]any{
			"sessionId": sessionID,
			"configId":  configID,
			"value":     value,
		}, &res, onLateSetter(configID))
		if err != nil {
			if status != WriteNone || errors.Is(err, ErrUnknown) {
				cc.markDirty(configID, dirtyBound(meta))
			} else {
				cc.RevokeConfirmed()
			}
			return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
		}
		parsed, err := ParseConfigOptions(res.ConfigOptions)
		if err != nil {
			cc.markDirty(configID, dirtyBound(meta))
			return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
		}
		if configID == "mode" && !parsed.HasMode {
			cc.markDirty("mode", dirtyBound(meta))
			return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
		}
		if drainThrough != nil {
			if err := drainThrough(ctx, meta.EventsBefore); err != nil {
				cc.markDirty(configID, dirtyBound(meta))
				return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
			}
		}
		cc.ObserveResponse(parsed, meta)
		if err := drainCurrent(); err != nil {
			cc.RevokeConfirmed()
			return ConfigSnapshot{}, driver.ErrSettingsUnconfirmed
		}
		return cc.Snapshot(), nil
	}

	snap := cc.Snapshot()

	// 1. Enforce safe default execution mode; never elevate to accept-edits or auto.
	// Even if configOptions omitted the mode control, an observed non-default mode
	// must be reset or rejected fail-closed.
	if (snap.HasMode || snap.CurrentMode != "") && snap.CurrentMode != SafeDefaultMode {
		if !snap.HasMode || !slices.Contains(snap.ModeValues, SafeDefaultMode) {
			return ConfirmedTicket{}, driver.ErrSettingsUnconfirmed
		}
		var err error
		snap, err = setOption("mode", SafeDefaultMode)
		if err != nil || snap.CurrentMode != SafeDefaultMode {
			return ConfirmedTicket{}, driver.ErrSettingsUnconfirmed
		}
	}

	// 2. Apply model first so dependent thought_level options refresh cleanly.
	targetModel := snap.CurrentModel
	if sel.Model != "" {
		targetModel = sel.Model
	}
	if _, ok := snap.FindModel(targetModel); !ok {
		return ConfirmedTicket{}, driver.ErrSettingsUnconfirmed
	}
	if snap.CurrentModel != targetModel {
		var err error
		snap, err = setOption("model", targetModel)
		if err != nil || snap.CurrentModel != targetModel {
			return ConfirmedTicket{}, driver.ErrSettingsUnconfirmed
		}
	}

	// 3. Re-evaluate dependent thought_level options for the active model.
	var actualThinking string
	if !snap.HasThinking {
		if sel.Thinking != "" {
			return ConfirmedTicket{}, driver.ErrSettingsUnconfirmed
		}
		actualThinking = ""
	} else {
		targetThinking := snap.CurrentThinking
		if sel.Thinking != "" {
			targetThinking = sel.Thinking
		}
		if !slices.Contains(snap.ThinkingValues, targetThinking) {
			return ConfirmedTicket{}, driver.ErrSettingsUnconfirmed
		}
		if sel.Thinking != "" || snap.CurrentThinking != targetThinking {
			var err error
			snap, err = setOption("thought_level", targetThinking)
			if err != nil {
				return ConfirmedTicket{}, driver.ErrSettingsUnconfirmed
			}
		}
		actualThinking = targetThinking
	}

	// 4. Verify live state and capture version before invoking the actor witness.
	if err := drainCurrent(); err != nil {
		return ConfirmedTicket{}, driver.ErrSettingsUnconfirmed
	}
	cc.mu.Lock()
	if !cc.matchesLocked(targetModel, actualThinking) {
		cc.confirmed = nil
		cc.mu.Unlock()
		return ConfirmedTicket{}, driver.ErrSettingsUnconfirmed
	}
	preVer := cc.version
	modeVal := ""
	if cc.snap.HasMode || cc.modeObserved {
		modeVal = cc.currentMode
	}
	cc.mu.Unlock()

	// 5. Invoke the actor's settings witness without holding locks, then re-verify
	// that no intervening notification changed version, model, thinking, or mode.
	if confirm != nil {
		if err := confirm(ctx, actualThinking); err != nil {
			cc.RevokeConfirmed()
			return ConfirmedTicket{}, err
		}
	}
	if err := drainCurrent(); err != nil {
		cc.RevokeConfirmed()
		return ConfirmedTicket{}, driver.ErrSettingsUnconfirmed
	}
	cc.mu.Lock()
	defer cc.mu.Unlock()
	if cc.version != preVer || !cc.matchesLocked(targetModel, actualThinking) {
		cc.confirmed = nil
		return ConfirmedTicket{}, driver.ErrSettingsUnconfirmed
	}
	ticket := ConfirmedTicket{
		Version:  preVer,
		Model:    targetModel,
		Thinking: actualThinking,
		Mode:     modeVal,
	}
	cc.confirmed = &ticket
	return ticket, nil
}
