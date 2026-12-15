package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/proto"
)

func pluginUsageChange(raw json.RawMessage) (proto.PluginSetUsageSourceParams, error) {
	var fields map[string]any
	if configShape(json.NewDecoder(bytes.NewReader(raw)), 0) == nil && json.Unmarshal(raw, &fields) == nil && len(fields) == 5 {
		var change proto.PluginSetUsageSourceParams
		change.ID, _ = fields["id"].(string)
		change.InstanceID, _ = fields["instanceId"].(string)
		change.Provider, _ = fields["provider"].(string)
		change.Item, _ = fields["item"].(string)
		enabled, ok := fields["enabled"].(bool)
		if ok && plugin.ValidateIDs([]string{change.ID}) == nil && validUsageSource(change.InstanceID, change.Provider, change.Item) {
			change.Enabled = enabled
			return change, nil
		}
	}
	return proto.PluginSetUsageSourceParams{}, problem(proto.CodeBadRequest, "expected a plugin usage source and boolean enabled")
}

func validUsageSource(instance, provider, item string) bool {
	return backendID.MatchString(instance) && backendID.MatchString(provider) && usageItemKey.MatchString(item)
}

// Labels are presentation only. Even identical display names in one instance
// get separate rows; neither the slug nor the ordinal participates in matching.
func usageSourceLabels(items []usageItem) []string {
	labels := make([]string, len(items))
	used := make(map[string]int)
	slug := func(name string) string {
		parts := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsNumber(r)
		})
		return strings.Join(parts, "-")
	}
	for i, item := range items {
		name := slug(item.Label)
		if name == "" {
			name = slug(item.Item)
		}
		base := item.InstanceID + "-" + name
		label := base
		for used[label] != 0 {
			used[base]++
			label = base + "-" + strconv.Itoa(used[base])
		}
		used[label] = 1
		labels[i] = label
	}
	return labels
}

func (s *Server) pluginUsageSources(plugins []proto.PluginInfo) []proto.PluginUsageSource {
	items := s.usageItems()
	labels := usageSourceLabels(items)
	off := make(map[disabledUsage]bool)
	for id, filters := range s.pluginUsage.filters(s.plugins.manager.IDs()) {
		for _, source := range filters {
			off[disabledUsage{id, source}] = true
		}
	}
	var sources []proto.PluginUsageSource
	for _, info := range plugins {
		if !info.Usage {
			continue
		}
		for i, item := range items {
			sources = append(sources, proto.PluginUsageSource{
				ID: info.ID, InstanceID: item.InstanceID, Provider: item.Provider, Item: item.Item,
				Label: labels[i], Enabled: !off[disabledUsage{info.ID, item.UsageSource}],
			})
		}
	}
	return sources
}

// The caller holds reloadMu across discovery, commit and publication.
// Never stage a plugin or run its source to change an input filter.
func (s *Server) setPluginUsageSource(list *proto.PluginList, change proto.PluginSetUsageSourceParams) error {
	key := disabledUsage{change.ID, plugin.UsageSource{InstanceID: change.InstanceID, Provider: change.Provider, Item: change.Item}}
	items := s.usageItems()
	if !slices.ContainsFunc(list.Plugins, func(p proto.PluginInfo) bool { return p.ID == key.ID && p.Usage }) ||
		!slices.ContainsFunc(items, func(item usageItem) bool { return item.UsageSource == key.UsageSource }) {
		return problem(proto.CodeBadRequest, "unknown plugin usage source")
	}
	active := s.plugins.manager.IDs()
	off := s.pluginUsage.forEdit(change.ID, active)
	i := slices.Index(off, key)
	if (i < 0) == change.Enabled {
		return nil
	}
	if change.Enabled {
		off = slices.Delete(off, i, i+1)
	} else {
		off = append(off, key)
	}
	if !s.savePluginUsage(off, items) {
		return errors.New("could not save plugin usage settings")
	}
	s.applyPluginUsage(active)
	s.refreshPluginSubscriptions()
	list.UsageSources = s.pluginUsageSources(list.Plugins)
	s.broadcast(proto.EventPluginsChanged, struct{}{})
	return nil
}
