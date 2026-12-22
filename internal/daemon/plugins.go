package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"reflect"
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
	enabled        atomic.Bool
	cardsChanged   chan struct{}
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
	b.cardsChanged = make(chan struct{}, 1)
	b.manager = plugin.New(s.cfg.StateDir, b.wakeCards)
	b.summaryChanged = make(chan struct{}, 1)
	b.manager.SetSummaryChanged(b.wakeSummaries)
	b.manager.SetNotificationHost(s.ctx, s.info.Hostname, s.cfg.notificationTransport, s.cfg.pluginProxy)
	bindToolViews(b.manager, &b.views)
	if err := b.manager.Reload(s.cfg.Plugins); err != nil {
		log.Printf("mogud: load plugins: %v", err)
	}
	b.enabled.Store(len(b.manager.IDs()) != 0)
	s.info.PluginCommands, s.info.PluginBindings = b.registry()
	s.info.PluginWidgets = s.widgets()
	s.info.PluginSidebar = pluginCards(b.manager.Sidebar())
}

func (b *pluginBridge) wakeCards() {
	select {
	case b.cardsChanged <- struct{}{}:
	default:
	}
}

func (s *Server) dashboardCards() ([]view.PluginCard, []view.PluginMeterCard) {
	cards := s.plugins.manager.Cards()
	var meters []view.PluginMeterCard
	if _, quota := s.quotaSnapshot(); quota != nil {
		meters = append(meters, *quota)
	}
	return pluginCards(cards), meters
}

func (s *Server) widgets() []proto.PluginWidget {
	src := s.plugins.manager.Widgets()
	out := make([]proto.PluginWidget, len(src)) // [] explicitly clears older registrations
	for i, w := range src {
		out[i] = proto.PluginWidget(w)
	}
	if s.quotaEnabled && s.quotaAvailable {
		out = append(out, proto.PluginWidget{Kind: "meter", ID: "quota", Title: "QUOTA"})
	}
	return out
}

func (b *pluginBridge) registry() ([]string, map[string]proto.PluginBinding) {
	names, bindings := b.manager.Registry()
	out := make(map[string]proto.PluginBinding, len(bindings))
	for host, b := range bindings {
		out[host] = proto.PluginBinding(b)
	}
	return names, out
}

func (s *Server) publishPluginRegistry() {
	names, bindings := s.plugins.registry()
	widgets := s.widgets()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Equal(s.info.PluginCommands, names) || !maps.Equal(s.info.PluginBindings, bindings) {
		s.info.PluginCommands, s.info.PluginBindings = names, bindings
		s.broadcastLocked(event(proto.EventPluginCommandsChanged, proto.PluginCommands{Commands: nonNilJSONSlice(names), Bindings: bindings}))
	}
	var changed proto.PluginsChanged
	if !slices.Equal(s.info.PluginWidgets, widgets) {
		s.info.PluginWidgets = widgets
		changed.Widgets = widgets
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

func pluginCards(src []plugin.Card) []view.PluginCard {
	cards := make([]view.PluginCard, len(src)) // empty replacements must encode as []
	for i, c := range src {
		cards[i] = pluginCard(c)
	}
	return cards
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

// Dashboard updates are subscriber-only. The sidebar and quota footer
// go to all peers, so coalesce bursts: recheck the latest snapshot after
// the cooldown expires, even if no further wakeup arrives.
func (s *Server) watchPluginCards() {
	var cooldown <-chan time.Time
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.plugins.cardsChanged:
			s.dashboard.refreshPluginCards()
			if cooldown != nil {
				continue
			}
		case <-cooldown:
			cooldown = nil
		}

		items := pluginCards(s.plugins.manager.Sidebar())
		footer, _ := s.quotaSnapshot()
		s.mu.Lock()
		// daemon.info always returns the last published state. A peer that
		// connects during a burst receives the pending update after it.
		sidebarChanged := !reflect.DeepEqual(s.info.PluginSidebar, items) || !reflect.DeepEqual(s.info.PluginFooter, footer)
		if sidebarChanged {
			s.info.PluginSidebar, s.info.PluginFooter = items, footer
			s.broadcastLocked(event(proto.EventPluginSidebarChanged, proto.PluginSidebar{Items: items, Footer: footer}))
		}
		s.mu.Unlock()
		if sidebarChanged {
			cooldown = time.After(200 * time.Millisecond)
		}
	}
}

// Only an omitted binding means a slash command. Decoding a JSON null
// straight into a string would silently turn a bad activation into one.
func pluginRunParams(p *peer, f proto.Frame) (proto.PluginRunParams, bool) {
	v, ok := requestParams[struct {
		proto.PluginRunParams
		RawBinding json.RawMessage `json:"binding"`
	}](p, f)
	if ok && v.RawBinding != nil && (json.Unmarshal(v.RawBinding, &v.Binding) != nil || v.Binding == "") {
		p.reply(f.ID, nil, problem(proto.CodeBadRequest, "invalid plugin binding"))
		return proto.PluginRunParams{}, false
	}
	return v.PluginRunParams, ok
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

func (s *Server) runPlugin(p *peer, id uint64, run func(context.Context) (plugin.Result, error)) {
	s.withPluginSlot(p, id, 2*time.Second, func(ctx context.Context) {
		r, err := run(ctx)
		out := proto.PluginRunResult{Notify: r.Notify, Editor: r.Editor, ForwardNative: r.ForwardNative}
		if err == nil && r.Open != "" {
			err = json.Unmarshal([]byte(r.Open), &out.Open)
		}
		p.reply(id, out, err)
	})
}
