package daemon

import (
	"errors"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/proto"
)

// Readers (including session actors) never wait on reloadMu. The startup
// Config, used by other goroutines, remains immutable.
// Notification delivery belongs to the plugin host, not to these settings.
type hotSettings struct {
	handoffLimit int
}

func (s *Server) applySettings(maxBytes int, adaptive bool) {
	next := hotSettings{handoffLimit: maxBytes}
	if adaptive {
		next.handoffLimit = min(DefaultHandoffBytes, handoff.DefaultBudget)
	}
	s.settings.Store(&next)
}

// Reload handles local SIGHUP. Report partial failures on stderr as well.
func (s *Server) Reload() error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	result, err := s.reload()
	if err == nil && len(result.Errors) != 0 {
		err = errors.New(strings.Join(result.Errors, "\n"))
	}
	return err
}

func (s *Server) requestReload(p *peer, id uint64) {
	// Do not queue reloads or make the socket reader wait for Lua.
	if !s.reloadMu.TryLock() {
		p.reply(id, nil, problem(proto.CodeBusy, "reload already in progress"))
		return
	}
	s.wg.Go(func() {
		result, err := s.reload()
		s.reloadMu.Unlock()
		p.reply(id, result, err)
	})
}

// Both entry points hold reloadMu across the read, staging and publication.
// No paths, settings or plugin source are ever supplied by the caller.
func (s *Server) reload() (proto.ReloadResult, error) {
	var result proto.ReloadResult
	if s.ctx.Err() != nil {
		return result, problem(proto.CodeUnavailable, "daemon shutting down")
	}
	if s.cfg.StateDir == "" {
		return result, errors.New("reload requires a state directory")
	}
	cfg, err := LoadConfig(s.cfg.StateDir)
	if err != nil {
		// Parsing errors can quote private configuration, even header values.
		return result, errors.New("invalid or unreadable mogud.json; keeping current configuration and plugins")
	}
	result.Errors = []string{}
	if err := s.plugins.manager.Reload(cfg.Plugins); err != nil {
		// The manager joins one sanitized diagnostic per failed plugin.
		result.Errors = strings.Split(err.Error(), "\n")
	}
	var maxBytes int
	if cfg.Handoff.MaxBytes != nil {
		maxBytes = *cfg.Handoff.MaxBytes
	}
	s.applySettings(maxBytes, cfg.Handoff.MaxBytes == nil)
	// A partial reload can replace some plugins and retain others.
	result.Plugins = s.pluginsUpdated()
	return result, nil
}

// Keep the daemon-wide views and subscriptions in sync after both bulk
// reloads and single-plugin updates. The manager wakes the card watcher.
func (s *Server) pluginsUpdated() []string {
	active := s.plugins.manager.IDs()
	s.plugins.enabled.Store(len(active) != 0)
	s.refreshBackendSubscriptions()
	s.refreshPluginSubscriptions()
	s.publishPluginCommands()
	s.broadcast(proto.EventPluginsChanged, struct{}{})
	return active
}
