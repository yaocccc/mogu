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
	plugin.UsageSource
}

// Never persist PlanQuota values, accounts or plugin source. Disabled keys
// can outlive the plugin, the instance or a particular window in its report.
type pluginUsageState struct {
	Disabled []disabledUsage `json:"disabled"`
	Items    []usageItem     `json:"items"`
}

// The quota example replaced planUsage. Seed its filters before staging a
// replacement, including a hot enable with cached rows. A running planUsage
// or explicit quota filters keep the two plugins independent.
func (state pluginUsageState) inheritsQuota(active []string) bool {
	return !slices.Contains(active, "planUsage") &&
		slices.ContainsFunc(state.Disabled, func(k disabledUsage) bool { return k.ID == "planUsage" }) &&
		!slices.ContainsFunc(state.Disabled, func(k disabledUsage) bool { return k.ID == "quota" })
}

func (state pluginUsageState) filters(active []string) map[string][]plugin.UsageSource {
	filters := make(map[string][]plugin.UsageSource)
	for _, key := range state.Disabled {
		filters[key.ID] = append(filters[key.ID], key.UsageSource)
	}
	if state.inheritsQuota(active) {
		filters["quota"] = filters["planUsage"]
	}
	return filters
}

func (s *Server) applyPluginUsage(active []string) {
	filters := s.pluginUsage.filters(active)
	// A single reload can retire planUsage and stage quota from cached
	// values. Keep that first render filtered even before the swap. If both
	// remain live, the post-swap refresh restores their separate choices.
	if !slices.Contains(active, "quota") && len(filters["quota"]) == 0 {
		filters["quota"] = filters["planUsage"]
	}
	s.plugins.manager.SetDisabledUsage(filters)
}

// Only a user edit to the replacement commits the renamed keys. Migrating
// them together allows enabling the last disabled source to survive restart.
func (state pluginUsageState) forEdit(id string, active []string) []disabledUsage {
	out := slices.Clone(state.Disabled)
	if id != "quota" || !state.inheritsQuota(active) {
		return out
	}
	for i := range out {
		if out[i].ID == "planUsage" {
			out[i].ID = "quota"
		}
	}
	return out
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
		key := disabledUsage{UsageSource: item.UsageSource}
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
	if s.cfg.StateDir == "" {
		return
	}
	state, ok := readPluginUsage(filepath.Join(s.cfg.StateDir, pluginUsageFile))
	if !ok {
		return
	}
	s.pluginUsage = state
	s.restoreUsageItems(state.Items)
	s.applyPluginUsage(s.plugins.manager.IDs())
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
	items = slices.Clone(items)
	if items == nil {
		items = []usageItem{}
	}
	for _, item := range s.pluginUsage.Items {
		if !current[group{item.InstanceID, item.Provider}] {
			items = append(items, item)
		}
	}
	if slices.Equal(items, s.pluginUsage.Items) && slices.Equal(disabled, s.pluginUsage.Disabled) {
		return true
	}
	if disabled == nil {
		disabled = []disabledUsage{}
	}
	next := pluginUsageState{Disabled: disabled, Items: items}
	if !next.valid() {
		return false
	}
	data, err := json.Marshal(next)
	if err != nil || len(data)+1 > pluginUsageLimit {
		return false
	}
	// Do not replace malformed, unsafe or externally changed state.
	path := filepath.Join(s.cfg.StateDir, pluginUsageFile)
	prev, ok := readPluginUsage(path)
	if !ok || !slices.Equal(prev.Disabled, s.pluginUsage.Disabled) || !slices.Equal(prev.Items, s.pluginUsage.Items) {
		return false
	}
	write := statefile.WriteOptions{Pattern: ".plugin-usage-*.tmp", ExactMode: true, Sync: true}
	if s.ctx.Err() != nil || write.Write(path, append(data, '\n')) != nil {
		return false
	}
	s.pluginUsage = next
	return true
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
