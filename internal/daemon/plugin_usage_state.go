package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/daemon/quota"
	"github.com/yaocccc/mogu/internal/statefile"
)

const (
	pluginUsageFile  = "plugin-usage.json"
	pluginUsageLimit = 1 << 20
)

type disabledUsage struct {
	ID string `json:"id"`
	usageSource
}

// Never persist PlanQuota values, accounts or plugin source. Disabled keys
// can outlive the plugin, the instance or a particular window in its report.
type pluginUsageState struct {
	Disabled []disabledUsage `json:"disabled"`
	Items    []usageItem     `json:"items"`

	legacyPlanOnly bool // from mogud.json, never persisted here
}

func (state pluginUsageState) hasLegacyFilters() bool {
	return slices.ContainsFunc(state.Disabled, func(k disabledUsage) bool { return k.ID == "planUsage" })
}

// A manual config edit can change which exclusions win before reload.
// Once migrated, the old precedence no longer matters.
func (state pluginUsageState) filtersCurrent(cfg FileConfig) bool {
	return state.legacyPlanOnly == cfg.legacyPlanOnly || !state.hasLegacyFilters()
}

// Explicit quota filters win, except when only planUsage was running:
// then retain its exclusions as well, even if stale quota keys exist.
func (state pluginUsageState) forEdit() []disabledUsage {
	explicit := make(map[usageSource]bool)
	for _, key := range state.Disabled {
		if key.ID == "quota" {
			explicit[key.usageSource] = true
		}
	}
	out := make([]disabledUsage, 0, len(state.Disabled))
	for _, key := range state.Disabled {
		if key.ID == "planUsage" {
			if explicit[key.usageSource] || (!state.legacyPlanOnly && len(explicit) != 0) {
				continue
			}
			key.ID = "quota"
		}
		out = append(out, key)
	}
	return out
}

func (state pluginUsageState) filters() map[usageSource]bool {
	off := make(map[usageSource]bool)
	for _, key := range state.forEdit() {
		if key.ID == "quota" {
			off[key.usageSource] = true
		}
	}
	return off
}

func (state pluginUsageState) valid() bool {
	seen := make(map[disabledUsage]bool)
	for _, key := range state.Disabled {
		if plugin.ValidateIDs([]string{key.ID}) != nil || !validUsageSource(key.InstanceID, key.Provider, key.Item) || seen[key] {
			return false
		}
		seen[key] = true
	}
	for _, item := range state.Items {
		key := disabledUsage{usageSource: item.usageSource}
		if !validUsageSource(item.InstanceID, item.Provider, item.Item) || usageLabel(item.Label, item.Item) != item.Label || seen[key] {
			return false
		}
		seen[key] = true
	}
	return state.Disabled != nil && state.Items != nil
}

func readPluginUsage(path string) (pluginUsageState, bool) {
	var raw json.RawMessage
	if err := statefile.ReadJSON(path, pluginUsageLimit, quota.PrivateMode, &raw); err != nil {
		return pluginUsageState{}, errors.Is(err, os.ErrNotExist)
	}
	var state pluginUsageState
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	ok := utf8.Valid(raw) && configShape(json.NewDecoder(bytes.NewReader(raw)), 0) == nil && dec.Decode(&state) == nil && state.valid()
	return state, ok
}

// Startup only. Bind the directory and filters before initUsage evaluates
// demand, so a fully disabled group does not make even one request.
func (s *Server) restorePluginUsage() {
	s.quotaEnabled = slices.ContainsFunc(s.cfg.Plugins, legacyQuotaID)
	if s.cfg.StateDir == "" {
		return
	}
	cfg, err := LoadConfig(s.cfg.StateDir)
	if cfg.PlanUsage != nil && err == nil {
		s.quotaEnabled = cfg.quotaEnabled()
	}
	state, ok := readPluginUsage(filepath.Join(s.cfg.StateDir, pluginUsageFile))
	if !ok {
		return
	}
	state.legacyPlanOnly = cfg.legacyPlanOnly
	s.pluginUsage = state
	s.restoreUsageItems(state.Items)
	s.quotaAvailable = err == nil && s.canSaveQuota()
}

func (s *Server) canSaveQuota() bool {
	if s.cfg.NoPlanUsage || s.cfg.StateDir == "" {
		return false
	}
	dir, err := os.Lstat(s.cfg.StateDir)
	return err == nil && dir.IsDir() && ownedByUser(dir) && quota.PrivateMode(dir.Mode()) && dir.Mode().Perm()&0700 == 0700
}

func (s *Server) usageStateCurrent() bool {
	prev, ok := readPluginUsage(filepath.Join(s.cfg.StateDir, pluginUsageFile))
	return ok && slices.Equal(prev.Disabled, s.pluginUsage.Disabled) && slices.Equal(prev.Items, s.pluginUsage.Items)
}

// items is the whole catalog of the registered groups and replaces them,
// even when a group's last report was empty. Keep the last known items of
// absent instances but never offer them unless initUsage binds them again.
func (s *Server) savePluginUsage(disabled []disabledUsage, items []usageItem) bool {
	type group struct{ instance, provider string }
	current := make(map[group]bool)
	// Only the immutable fields: items belong to usage.mu.
	for i := range s.usageGroups {
		current[group{s.usageGroups[i].instanceID, s.usageGroups[i].provider}] = true
	}
	for _, item := range items {
		current[group{item.InstanceID, item.Provider}] = true
	}
	items = nonNilJSONSlice(slices.Clone(items))
	for _, item := range s.pluginUsage.Items {
		if !current[group{item.InstanceID, item.Provider}] {
			items = append(items, item)
		}
	}
	if slices.Equal(items, s.pluginUsage.Items) && slices.Equal(disabled, s.pluginUsage.Disabled) {
		return true
	}
	next := s.pluginUsage
	next.Disabled, next.Items = nonNilJSONSlice(disabled), items
	if !next.valid() {
		return false
	}
	data, err := json.Marshal(next)
	if err != nil || len(data)+1 > pluginUsageLimit {
		return false
	}
	// Do not replace malformed, unsafe or externally changed state.
	path := filepath.Join(s.cfg.StateDir, pluginUsageFile)
	if !s.canSaveQuota() || !s.usageStateCurrent() {
		return false
	}
	write := statefile.WriteOptions{Pattern: ".plugin-usage-*.tmp", ExactMode: true, Sync: true}
	if s.ctx.Err() != nil || write.Write(path, append(data, '\n')) != nil {
		return false
	}
	s.pluginUsage = next
	return true
}

// Normalize before replacing the plugin list with an explicit switch.
// If the config write fails, both the old and new configs still see the
// same filters. Never migrate on a read, a catalog refresh or a no-op.
func (s *Server) migrateUsageFilters(cfg FileConfig) bool {
	if !s.quotaAvailable || !s.canSaveQuota() || (cfg.legacyPlugins != nil && !s.usageStateCurrent()) {
		return false
	}
	if !s.pluginUsage.hasLegacyFilters() {
		return true
	}
	return cfg.legacyPlanOnly == s.pluginUsage.legacyPlanOnly &&
		s.savePluginUsage(s.pluginUsage.forEdit(), s.pluginUsage.Items)
}

// Called after releasing usage.mu. A catalog refresh is best effort; the
// next settings commit always takes a fresh snapshot, even after an IO error.
func (s *Server) rememberUsageItems() {
	if s.cfg.StateDir == "" {
		return
	}
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	s.savePluginUsage(s.pluginUsage.Disabled, s.usageItems())
}
