package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/statefile"
)

// Do not let an omitted, null or duplicate enabled field turn into a disable.
// This is a target state for an ID, not a way to supply Lua or edit arbitrary
// fields of mogud.json. configShape rejects ambiguous keys and nulls.
func pluginChange(raw json.RawMessage) (proto.PluginSetEnabledParams, error) {
	var fields map[string]any
	if configShape(json.NewDecoder(bytes.NewReader(raw)), 0) == nil && json.Unmarshal(raw, &fields) == nil && len(fields) == 2 {
		id, _ := fields["id"].(string)
		enabled, ok := fields["enabled"].(bool)
		if ok && plugin.ValidateIDs([]string{id}) == nil {
			return proto.PluginSetEnabledParams{ID: id, Enabled: enabled}, nil
		}
	}
	return proto.PluginSetEnabledParams{}, problem(proto.CodeBadRequest, "expected a plugin ID and boolean enabled")
}

func (s *Server) requestPluginSettings(p *peer, f proto.Frame) {
	var reload proto.PluginReloadParams
	var change proto.PluginSetEnabledParams
	var source proto.PluginSetUsageSourceParams
	var err error
	switch f.Method {
	case proto.MethodPluginsReload:
		var fields map[string]any
		if configShape(json.NewDecoder(bytes.NewReader(f.Params)), 0) != nil || json.Unmarshal(f.Params, &fields) != nil || len(fields) != 1 {
			err = problem(proto.CodeBadRequest, "expected one configured plugin ID")
		} else if reload.ID, _ = fields["id"].(string); plugin.ValidateIDs([]string{reload.ID}) != nil {
			err = problem(proto.CodeBadRequest, "invalid plugin ID")
		}
	case proto.MethodPluginsSetEnabled:
		change, err = pluginChange(f.Params)
	case proto.MethodPluginsSetUsageSource:
		source, err = pluginUsageChange(f.Params)
	default:
		if _, ok := requestParams[struct{}](p, f); !ok {
			return
		}
	}
	if err != nil {
		p.reply(f.ID, nil, err)
		return
	}
	read := f.Method == proto.MethodPluginsList

	// Register before Close starts waiting. Never wait for the config lock,
	// filesystem or Lua on the connection's request reader. All peers may
	// refresh concurrently after an invalidation, so reads wait rather than
	// returning busy.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil || s.cfg.StateDir == "" {
		p.reply(f.ID, nil, problem(proto.CodeUnavailable, "plugin settings unavailable"))
		return
	}
	if !read && !s.reloadMu.TryLock() {
		p.reply(f.ID, nil, problem(proto.CodeBusy, "plugin settings or reload in progress"))
		return
	}
	id := f.ID
	s.wg.Go(func() {
		if read {
			s.reloadMu.Lock()
		}
		if s.ctx.Err() != nil {
			s.reloadMu.Unlock()
			p.reply(id, nil, problem(proto.CodeUnavailable, "daemon shutting down"))
			return
		}
		if read && p.ctx.Err() != nil {
			s.reloadMu.Unlock()
			return // disconnected while queued; don't scan plugin sources
		}
		var result proto.PluginList
		var err error
		if reload.ID != "" {
			err = s.reloadPlugin(reload.ID)
		}
		if err == nil {
			result, err = s.pluginSettings(change)
		}
		if err == nil && source.ID != "" {
			err = s.setPluginUsageSource(&result, source)
		}
		// A client may issue its next mutation as soon as it sees the
		// reply. Release reloadMu first, keeping the enqueue ordered with
		// other replies and change broadcasts under s.mu. Encode outside
		// the server lock so large catalogs don't stall unrelated peers.
		msg := replyMessage(id, result, err)
		s.mu.Lock()
		s.reloadMu.Unlock()
		p.send(msg)
		s.mu.Unlock()
	})
}

func (s *Server) reloadPlugin(id string) error {
	cfg, err := LoadConfig(s.cfg.StateDir)
	if err != nil {
		return errors.New("invalid or unreadable mogud.json")
	}
	if !slices.Contains(cfg.Plugins, id) {
		return problem(proto.CodeBadRequest, "plugin is not enabled")
	}
	if err := s.plugins.manager.ReloadOne(id); err != nil {
		s.broadcast(proto.EventPluginsChanged, struct{}{})
		return errors.New("plugin reload failed")
	}
	s.pluginsUpdated()
	return nil
}

// The configured list may differ from the active set after a partial reload.
// Keep the two distinct; never write back the manager's IDs as configuration.
func (s *Server) pluginSettings(change proto.PluginSetEnabledParams) (proto.PluginList, error) {
	var result proto.PluginList
	var ids []string
	if change.ID != "" {
		var err error
		ids, err = s.setPluginEnabled(change)
		if err != nil {
			return result, err
		}
		s.pluginsUpdated()
	} else {
		cfg, err := LoadConfig(s.cfg.StateDir)
		if err != nil {
			return result, errors.New("invalid or unreadable mogud.json")
		}
		ids = cfg.Plugins
	}
	entries, err := s.plugins.manager.List(ids)
	if err != nil {
		return result, errors.New("could not list plugins")
	}
	result.Plugins = make([]proto.PluginInfo, len(entries))
	for i, entry := range entries {
		result.Plugins[i] = proto.PluginInfo(entry)
	}
	result.UsageSources = s.pluginUsageSources(result.Plugins)
	return result, nil
}

func (s *Server) setPluginEnabled(change proto.PluginSetEnabledParams) ([]string, error) {
	path := filepath.Join(s.cfg.StateDir, proto.DaemonConfigFile)
	unlock, err := statefile.LockPreferences(path + ".lock")
	if err != nil {
		return nil, errors.New("could not lock mogud.json")
	}
	defer unlock()
	// Config errors can include private paths and credentials.
	invalid := errors.New("invalid or unreadable mogud.json")
	data, err := readConfigData(path)
	if err != nil {
		return nil, invalid
	}
	cfg, err := decodeConfig(path, data)
	if err != nil {
		return nil, invalid
	}
	ids := cfg.Plugins
	i := slices.Index(ids, change.ID)
	changed := (i >= 0) != change.Enabled
	if changed {
		if change.Enabled {
			ids = append(ids, change.ID)
		} else {
			ids = slices.Delete(ids, i, i+1)
		}
		if err := plugin.ValidateIDs(ids); err != nil {
			return nil, problem(proto.CodeBadRequest, err.Error())
		}
	}
	err = s.plugins.manager.SetEnabled(change.ID, change.Enabled, func() error {
		if !changed {
			now, err := readConfigData(path)
			if err != nil || !bytes.Equal(data, now) {
				return invalid
			}
			return s.ctx.Err()
		}
		return writeConfigList(path, data, "plugins", ids, func(check FileConfig) bool {
			return s.ctx.Err() == nil && slices.Equal(check.Plugins, ids)
		})
	})
	return ids, err
}
