package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"sync/atomic"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/daemon/plugin/notify"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// The bridge is the only link between plugin VMs and daemon state. The
// manager sees neither a handle nor a peer, just bounded values and a wakeup.
type pluginBridge struct {
	manager        *plugin.Manager
	views          atomic.Pointer[toolview.Registry]
	summaryChanged chan struct{}
	slots          chan struct{}
}

func (b *pluginBridge) toolViews() *toolview.Registry {
	if b != nil {
		if r := b.views.Load(); r != nil {
			return r
		}
	}
	return toolview.Defaults()
}

func validatePlugins(cfg Config) error {
	if len(cfg.Plugins) != 0 && cfg.StateDir == "" {
		return errors.New("plugins require a state directory")
	}
	return plugin.ValidateIDs(cfg.Plugins)
}

// CheckPlugin returns a bounded problem code for a plugin source.
// Checks are local, read-only and do not execute the plugin.
func CheckPlugin(dir, id string) string {
	return plugin.Check(dir, id)
}

// Compile during setup, but only expose the complete set of templates once
// the manager commits its staged VMs. Readers never need a plugin lock.
func bindToolViews(m *plugin.Manager, dst *atomic.Pointer[toolview.Registry]) {
	m.SetToolViewHost(func(id, kind string, raw []byte) (plugin.ToolView, error) {
		return toolview.CompileKind(id, kind, raw)
	}, func(views []plugin.ToolView) {
		if len(views) == 0 {
			dst.Store(nil)
			return
		}
		templates := make([]*toolview.Template, len(views))
		for i, v := range views {
			// Only the validator above can produce these declarations.
			templates[i] = v.(*toolview.Template)
		}
		dst.Store(toolview.WithDefaults(templates...))
	})
}

// PluginHTTPProxy is the host:port of the proxy that carries plugin HTTP
// requests, or "" when they connect directly.
func (s *Server) PluginHTTPProxy() string {
	if p := s.cfg.pluginProxy; p != nil {
		return p.Host
	}
	return ""
}

func (s *Server) initPlugins() {
	b := &s.plugins
	b.slots = make(chan struct{}, 16)
	b.manager = plugin.New(s.cfg.StateDir)
	b.summaryChanged = make(chan struct{}, 1)
	b.manager.SetSummaryChanged(b.wakeSummaries)
	b.manager.SetNotificationHost(s.ctx, s.info.Hostname, s.cfg.notificationTransport, s.cfg.pluginProxy)
	bindToolViews(b.manager, &b.views)
	if err := b.manager.Reload(s.cfg.Plugins); err != nil {
		log.Printf("mogud: load plugins: %v", err)
	}
	s.info.PluginCommands = b.manager.Commands()
	s.info.PluginSummaries = s.summaries()
}

func (s *Server) summaries() []proto.PluginSummary {
	src := s.plugins.manager.SummaryRegistrations()
	out := make([]proto.PluginSummary, len(src)) // [] explicitly clears older registrations
	for i, w := range src {
		out[i] = proto.PluginSummary(w)
	}
	return out
}

func (s *Server) publishPluginRegistry() {
	names := s.plugins.manager.Commands()
	summaries := s.summaries()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Equal(s.info.PluginCommands, names) {
		s.info.PluginCommands = names
		s.broadcastLocked(event(proto.EventPluginCommandsChanged, proto.PluginCommands{Commands: nonNilJSONSlice(names)}))
	}
	var changed proto.PluginsChanged
	if !slices.Equal(s.info.PluginSummaries, summaries) {
		s.info.PluginSummaries = summaries
		changed.Summaries = summaries
	}
	s.broadcastLocked(event(proto.EventPluginsChanged, changed))
}

func (h *handle) sendNotice(e notify.Event) {
	if m := h.s.plugins.manager; m != nil {
		m.EmitNotice(h.notificationGeneration, e)
	}
}

// The manager owns notification targets and delivery. These wrappers tolerate a
// server without plugins (some tests build one directly).
func (b *pluginBridge) hasEvents() bool {
	return b.manager != nil && b.manager.HasEvents()
}

func (b *pluginBridge) notificationGeneration() uint64 {
	if b.manager == nil {
		return 0
	}
	return b.manager.NotificationGeneration()
}

// event == "" asks whether the generation has any active subscription.
func (b *pluginBridge) notificationSubscribed(generation uint64, event string) bool {
	return b.manager != nil && b.manager.NotificationSubscribed(generation, event)
}

func pluginCard(c plugin.Card) view.PluginCard {
	card := view.PluginCard{ID: c.ID, Title: c.Title, Text: c.Text}
	// Decode into a fresh view tree at the package boundary. A schema
	// mismatch can only lose rich display, never the plain fallback.
	var blocks []view.DisplayBlock
	if json.Unmarshal([]byte(c.Blocks), &blocks) == nil {
		card.Blocks = blocks
	}
	return card
}

func (s *Server) withPluginSlot(p *peer, id uint64, budget time.Duration, run func(context.Context)) {
	select {
	case s.plugins.slots <- struct{}{}:
	default:
		p.reply(id, nil, problem(proto.CodeBusy, "too many pending plugin commands"))
		return
	}
	s.wg.Go(func() {
		defer func() { <-s.plugins.slots }()
		ctx, cancel := context.WithTimeout(p.ctx, budget)
		defer cancel()
		run(ctx)
	})
}

func (s *Server) runPlugin(p *peer, id uint64, v proto.PluginRunParams) {
	s.withPluginSlot(p, id, 2*time.Second, func(ctx context.Context) {
		r, err := s.plugins.manager.RunWithSnapshot(ctx, v.Name, v.Args, s.pluginReader(p, v))
		out := proto.PluginRunResult{Notify: r.Notify, Editor: r.Editor}
		if err == nil && r.Open != "" {
			err = json.Unmarshal([]byte(r.Open), &out.Open)
		}
		p.reply(id, out, err)
	})
}
