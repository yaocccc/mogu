package daemon

import (
	"context"
	"errors"
	"maps"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/daemon/notify"
	"github.com/yaocccc/mogu/internal/proto"
)

// Readers (including session actors) never wait on reloadMu. The startup
// Config, used by other goroutines, remains immutable.
type hotSettings struct {
	handoffLimit int
	webhook      *notify.WebhookConfig
	generation   uint64 // changes only when the webhook target or headers change
	notifier     *notify.Dispatcher
	cancel       context.CancelFunc
}

func (s *Server) applySettings(cfg notify.Config, maxBytes int, adaptive bool) {
	old := s.settings.Load()
	var next hotSettings
	if old != nil {
		next = *old
	}
	next.handoffLimit = maxBytes
	if adaptive {
		next.handoffLimit = min(DefaultHandoffBytes, handoff.DefaultBudget)
	}

	a, b := next.webhook, cfg.Webhook
	if a == nil && b == nil || a != nil && b != nil && a.URL == b.URL && maps.Equal(a.Headers, b.Headers) {
		s.settings.Store(&next)
		return // preserve delivery of queued and in-flight notifications
	}
	next.generation++
	next.webhook, next.notifier, next.cancel = nil, nil, nil
	if b != nil {
		next.webhook = &notify.WebhookConfig{URL: b.URL, Headers: maps.Clone(b.Headers)}
		ctx, cancel := context.WithCancel(s.ctx)
		next.cancel = cancel
		next.notifier = notify.New(ctx, cfg, s.info.Hostname)
	}
	s.settings.Store(&next)
	if old != nil && old.cancel != nil {
		old.cancel()
		old.notifier.Wait() // never drain the old queue into the new target
	}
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
	result.Plugins = s.plugins.manager.IDs()
	s.plugins.enabled.Store(len(result.Plugins) != 0)
	var maxBytes int
	if cfg.Handoff.MaxBytes != nil {
		maxBytes = *cfg.Handoff.MaxBytes
	}
	s.applySettings(cfg.Notify, maxBytes, cfg.Handoff.MaxBytes == nil)
	s.publishPluginCommands()
	return result, nil
}
