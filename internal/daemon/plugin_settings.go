package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/proto"
)

// Do not let an omitted, null or duplicate enabled field turn into a disable.
// This is a target state for an ID, not a way to supply Lua or edit arbitrary
// fields of mogud.json. decodeStrictObject rejects ambiguous keys and nulls.
func pluginChange(raw json.RawMessage) (proto.PluginSetEnabledParams, error) {
	if fields, err := decodeStrictObject(raw); err == nil && len(fields) == 2 {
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
	var err error
	switch f.Method {
	case proto.MethodPluginsReload:
		if fields, e := decodeStrictObject(f.Params); e != nil || len(fields) != 1 {
			err = problem(proto.CodeBadRequest, "expected one configured plugin ID")
		} else if reload.ID, _ = fields["id"].(string); plugin.ValidateIDs([]string{reload.ID}) != nil {
			err = problem(proto.CodeBadRequest, "invalid plugin ID")
		}
	case proto.MethodPluginsSetEnabled:
		change, err = pluginChange(f.Params)
	case proto.MethodPluginsList:
		if _, ok := requestParams[struct{}](p, f); !ok {
			return
		}
	default:
		err = problem(proto.CodeUnknownMethod, "unknown method")
	}
	if err != nil {
		p.reply(f.ID, nil, err)
		return
	}
	s.requestSettings(p, f.ID, f.Method, func() (any, error) {
		if reload.ID != "" {
			if err := s.reloadPlugin(reload.ID); err != nil {
				return nil, err
			}
		}
		return s.pluginSettings(change)
	})
}

const maxPendingUsageSettings = 8

func (s *Server) requestSettings(p *peer, id uint64, method string, run func() (any, error)) {
	mu := &s.reloadMu
	tools := method == proto.MethodBackendTools || method == proto.MethodBackendSetToolDisabled || method == proto.MethodBackendSetToolHook
	delegates := method == proto.MethodDelegatesList || method == proto.MethodDelegatesUpdate
	if tools {
		mu = &s.backendToolsMu
	} else if delegates {
		mu = &s.delegatesMu
	}
	native := delegates || tools || method == proto.MethodUsageSettings || method == proto.MethodUsageSetEnabled || method == proto.MethodUsageSetSource
	wait := native || method == proto.MethodPluginsList
	// Register before Close starts waiting. Never wait for the config lock,
	// filesystem or Lua on the connection's request reader. All peers may
	// refresh concurrently after an invalidation, so reads wait rather than
	// returning busy.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil || (!native && s.cfg.StateDir == "") {
		p.reply(id, nil, problem(proto.CodeUnavailable, "plugin settings unavailable"))
		return
	}
	// Bound pending waiting settings reads and writes per connection before
	// starting any goroutine, including waits for catalog saves and plugin lists.
	if wait {
		if p.usagePending >= maxPendingUsageSettings {
			p.reply(id, nil, problem(proto.CodeBusy, "too many settings requests"))
			return
		}
		p.usagePending++
	} else if !mu.TryLock() {
		p.reply(id, nil, problem(proto.CodeBusy, "plugin settings or reload in progress"))
		return
	}
	s.wg.Go(func() {
		if wait {
			mu.Lock()
		}
		var msg outgoing
		disconnected := wait && p.ctx.Err() != nil
		if s.ctx.Err() != nil {
			msg = replyMessage(id, nil, problem(proto.CodeUnavailable, "daemon shutting down"))
		} else if !disconnected {
			result, err := run()
			msg = replyMessage(id, result, err)
		}
		// A client may issue its next mutation as soon as it sees the
		// reply. Unlock first, keeping the enqueue ordered with other
		// replies and change broadcasts under s.mu. Encode outside
		// the server lock so large catalogs don't stall unrelated peers.
		s.mu.Lock()
		mu.Unlock()
		if wait {
			p.usagePending--
		}
		if !disconnected {
			p.send(msg)
		}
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
	result.Plugins = make([]proto.PluginInfo, 0, len(entries))
	for _, entry := range entries {
		result.Plugins = append(result.Plugins, proto.PluginInfo(entry))
	}
	return result, nil
}

func (s *Server) setPluginEnabled(change proto.PluginSetEnabledParams) ([]string, error) {
	var ids []string
	err := withLockedConfig(s.cfg.StateDir, func(path string, data []byte, cfg FileConfig) error {
		ids = cfg.Plugins
		i := slices.Index(ids, change.ID)
		changed := (i >= 0) != change.Enabled
		if changed {
			if change.Enabled {
				ids = append(ids, change.ID)
			} else {
				ids = slices.Delete(ids, i, i+1)
			}
			if err := plugin.ValidateIDs(ids); err != nil {
				return problem(proto.CodeBadRequest, err.Error())
			}
		}
		return s.plugins.manager.SetEnabled(change.ID, change.Enabled, func() error {
			if !changed {
				now, err := readConfigData(path)
				if err != nil || !bytes.Equal(data, now) {
					return errConfigRead
				}
				return s.ctx.Err()
			}
			return writeConfigField(path, data, "plugins", ids, func(check FileConfig) bool {
				return s.ctx.Err() == nil && slices.Equal(check.Plugins, ids) && cfg.quotaEnabled() == check.quotaEnabled()
			})
		})
	})
	// Config errors can include private paths and credentials.
	switch {
	case errors.Is(err, errConfigLock):
		return nil, errConfigLock
	case errors.Is(err, errConfigRead):
		return nil, errConfigRead
	}
	return ids, err
}
