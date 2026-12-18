package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/statefile"
)

// Exact keys matter: the zero value of an absent enabled is not a request
// to disable anything. The old setter is only an alias for quota.
func usageChange(method string, raw json.RawMessage) (proto.UsageSetSourceParams, error) {
	var change proto.UsageSetSourceParams
	invalid := problem(proto.CodeBadRequest, "invalid usage settings parameters")
	if method == proto.MethodUsageSettings && len(raw) == 0 {
		return change, nil
	}
	var fields map[string]any
	if configShape(json.NewDecoder(bytes.NewReader(raw)), 0) != nil || json.Unmarshal(raw, &fields) != nil {
		return change, invalid
	}
	if method == proto.MethodUsageSettings && len(fields) == 0 {
		return change, nil
	}
	enabled, ok := fields["enabled"].(bool)
	if !ok || method == proto.MethodUsageSettings {
		return change, invalid
	}
	change.Enabled = enabled
	if method == proto.MethodUsageSetEnabled {
		if len(fields) != 1 {
			return change, invalid
		}
		return change, nil
	}
	if method == proto.MethodPluginsSetUsageSource {
		if fields["id"] != "quota" {
			return change, invalid
		}
		delete(fields, "id")
	}
	change.InstanceID, _ = fields["instanceId"].(string)
	change.Provider, _ = fields["provider"].(string)
	change.Item, _ = fields["item"].(string)
	if len(fields) != 4 || !validUsageSource(change.InstanceID, change.Provider, change.Item) {
		return change, invalid
	}
	return change, nil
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

func (s *Server) requestUsageSettings(p *peer, f proto.Frame) {
	change, err := usageChange(f.Method, f.Params)
	if err != nil {
		p.reply(f.ID, nil, err)
		return
	}
	s.requestSettings(p, f.ID, f.Method, func() (any, error) {
		switch f.Method {
		case proto.MethodUsageSetEnabled:
			err = s.setQuotaEnabled(change.Enabled)
		case proto.MethodUsageSetSource:
			err = s.setUsageSource(change)
		}
		if err != nil {
			return nil, err
		}
		return s.usageSettings(), nil
	})
}

// All settings operations hold reloadMu. Reads copy only the directory;
// they neither subscribe the peer nor wait for provider requests.
func (s *Server) usageSettings() proto.UsageSettings {
	items := s.usageItems()
	labels := usageSourceLabels(items)
	off := s.pluginUsage.filters()
	out := proto.UsageSettings{Enabled: s.quotaEnabled, Sources: make([]proto.UsageSource, len(items))}
	if s.quotaAvailable && s.canSaveQuota() && s.usageStateCurrent() {
		cfg, err := LoadConfig(s.cfg.StateDir)
		out.Available = err == nil && s.pluginUsage.filtersCurrent(cfg)
	}
	for i, item := range items {
		out.Sources[i] = proto.UsageSource{InstanceID: item.InstanceID, Provider: item.Provider, Item: item.Item,
			Label: labels[i], Enabled: !off[item.usageSource]}
	}
	return out
}

func (s *Server) reloadQuota(cfg FileConfig) {
	enabled, available := cfg.quotaEnabled(), s.canSaveQuota() && s.usageStateCurrent()
	if enabled != s.quotaEnabled || available != s.quotaAvailable || cfg.legacyPlanOnly != s.pluginUsage.legacyPlanOnly {
		s.pluginUsage.legacyPlanOnly = cfg.legacyPlanOnly
		s.quotaEnabled, s.quotaAvailable = enabled, available
		s.refreshQuota()
		s.broadcast(proto.EventUsageSettingsChanged, struct{}{})
	}
}

func (s *Server) setQuotaEnabled(enabled bool) error {
	if !s.quotaAvailable || !s.canSaveQuota() {
		return problem(proto.CodeUnavailable, "usage settings unavailable")
	}
	path := filepath.Join(s.cfg.StateDir, proto.DaemonConfigFile)
	unlock, err := statefile.LockPreferences(path + ".lock")
	if err != nil {
		return errors.New("could not lock mogud.json")
	}
	defer unlock()
	failed := errors.New("could not save usage settings")
	data, err := readConfigData(path)
	if err != nil {
		return failed
	}
	cfg, err := decodeConfig(path, data)
	if err != nil || !s.usageStateCurrent() {
		return failed
	}
	// The switch can start polling even when the disk value needs no write.
	if s.quotaEnabled != enabled && !s.pluginUsage.filtersCurrent(cfg) {
		return failed
	}
	if cfg.quotaEnabled() != enabled || (cfg.PlanUsage == nil && s.quotaEnabled != enabled) {
		if !s.migrateUsageFilters(cfg) {
			return failed
		}
		changes := map[string]any{"planUsage": enabled}
		if cfg.Plugins != nil {
			changes["plugins"] = cfg.Plugins
		}
		err = writeConfigFields(path, data, changes, func(check FileConfig) bool {
			return s.ctx.Err() == nil && check.quotaEnabled() == enabled && slices.Equal(check.Plugins, cfg.Plugins)
		})
		if err != nil {
			return failed
		}
	}
	if s.quotaEnabled != enabled {
		s.quotaEnabled = enabled
		s.refreshQuota()
		s.publishPluginRegistry()
		s.broadcast(proto.EventUsageSettingsChanged, struct{}{})
	}
	return nil
}

func (s *Server) setUsageSource(change proto.UsageSetSourceParams) error {
	key := disabledUsage{"quota", usageSource{change.InstanceID, change.Provider, change.Item}}
	items := s.usageItems()
	if !slices.ContainsFunc(items, func(item usageItem) bool { return item.usageSource == key.usageSource }) {
		return problem(proto.CodeBadRequest, "unknown usage source")
	}
	if !s.quotaAvailable || !s.canSaveQuota() {
		return problem(proto.CodeUnavailable, "usage settings unavailable")
	}
	off := s.pluginUsage.forEdit()
	i := slices.Index(off, key)
	if (i < 0) == change.Enabled {
		return nil
	}
	if change.Enabled {
		off = slices.Delete(off, i, i+1)
	} else {
		off = append(off, key)
	}
	cfg, err := LoadConfig(s.cfg.StateDir)
	if err != nil || !s.pluginUsage.filtersCurrent(cfg) || !s.savePluginUsage(off, items) {
		return errors.New("could not save usage settings")
	}
	s.refreshQuota()
	s.broadcast(proto.EventUsageSettingsChanged, struct{}{})
	return nil
}
