package daemon

import (
	"context"
	"errors"
	"log"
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
	manager      *plugin.Manager
	backend      atomic.Pointer[extensionConfig]
	views        atomic.Pointer[toolview.Registry]
	enabled      atomic.Bool
	cardsChanged chan struct{}
	slots        chan struct{}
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

// CheckPlugin returns a public source version and a bounded problem code.
// Checks are local, read-only and do not execute the plugin.
func CheckPlugin(dir, id string) (version, problem string) {
	return plugin.Check(dir, id)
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
	b.manager = plugin.New(s.cfg.StateDir, func() {
		select {
		case b.cardsChanged <- struct{}{}:
		default:
		}
	})
	b.manager.SetNotificationHost(s.ctx, s.info.Hostname, s.cfg.notificationTransport, s.cfg.pluginProxy)
	bindToolViews(b.manager, &b.views)
	b.manager.SetPanelValidator(func(raw string) error {
		_, err := decodePanel(raw)
		return err
	})
	if err := b.manager.Reload(s.cfg.Plugins); err != nil {
		log.Printf("mogud: load plugins: %v", err)
	}
	b.enabled.Store(len(b.manager.IDs()) != 0)
	s.refreshBackendSubscriptions()
	s.info.PluginCommands = b.manager.Commands()
	s.info.PluginWidgets = b.widgets()
	s.info.PluginSidebar, s.info.PluginFooter = b.sidebar()
	s.info.PlanPlacement = b.manager.PlanPlacement()
}

// Cache the presentation data even when no plugins are currently enabled:
// a later reload must not wait for a change in the provider's quota.
func (b *pluginBridge) setPlans(src []view.PlanQuota) {
	plans := make([]plugin.Plan, len(src))
	for i, p := range src {
		plans[i] = plugin.Plan{
			InstanceID: p.InstanceID, Provider: p.Provider, Item: p.Item, Label: p.Label, Short: p.Short,
			WindowMinutes: p.WindowMinutes, ResetAt: p.ResetAt, UnlimitedCredits: p.UnlimitedCredits,
		}
		if p.Credits != nil {
			plans[i].CreditsKnown = true
			plans[i].Credits = *p.Credits
		}
		if p.RemainingPercent != nil {
			plans[i].Known = true
			plans[i].RemainingPercent = *p.RemainingPercent
		}
	}
	b.manager.SetPlans(plans)
}

func (b *pluginBridge) setAccounts(src []view.Account) {
	accounts := make([]plugin.Account, len(src))
	for i, a := range src {
		accounts[i] = plugin.Account{InstanceID: a.InstanceID, Driver: a.Driver, Provider: a.Provider, Type: a.Type, Username: a.Username}
	}
	b.manager.SetAccounts(accounts)
}

func pluginSpans(src []plugin.Span) []view.PluginSpan {
	var spans []view.PluginSpan
	for _, s := range src {
		spans = append(spans, view.PluginSpan(s))
	}
	return spans
}

func pluginDetails(src []plugin.FooterDetail) []view.PluginFooterDetail {
	var details []view.PluginFooterDetail
	for _, d := range src {
		details = append(details, view.PluginFooterDetail{
			Label: d.Label, Value: d.Value, Spans: pluginSpans(d.Spans), Tone: d.Tone, ResetAt: d.ResetAt,
		})
	}
	return details
}

func pluginMeters(src []plugin.Meter) []view.PluginMeter {
	meters := make([]view.PluginMeter, len(src))
	for i, m := range src {
		meters[i] = view.PluginMeter(m)
	}
	return meters
}

func (b *pluginBridge) dashboard() ([]view.PluginCard, []view.PluginMeterCard) {
	cards, groups := b.manager.DashboardSnapshot()
	var meters []view.PluginMeterCard
	for _, group := range groups {
		meters = append(meters, view.PluginMeterCard{
			ID: group.ID, Title: group.Title, TitleZh: group.TitleZh, Variant: group.Variant, Popover: group.Popover,
			Meters: pluginMeters(group.Meters), Details: pluginDetails(group.Details),
		})
	}
	return pluginCards(cards), meters
}

func (b *pluginBridge) sidebar() ([]view.PluginCard, *view.PluginFooter) {
	items, f := b.manager.SidebarSnapshot()
	var footer *view.PluginFooter
	if len(f.Meters) != 0 || len(f.Details) != 0 {
		footer = &view.PluginFooter{
			Title: f.Title, TitleZh: f.TitleZh, Variant: f.Variant, Popover: f.Popover,
			Meters: pluginMeters(f.Meters), Details: pluginDetails(f.Details),
		}
	}
	return pluginCards(items), footer
}

func (b *pluginBridge) widgets() []proto.PluginWidget {
	src := b.manager.Widgets()
	out := make([]proto.PluginWidget, len(src)) // [] explicitly clears older registrations
	for i, w := range src {
		out[i] = proto.PluginWidget(w)
	}
	return out
}

func (s *Server) publishPluginRegistry() {
	names := s.plugins.manager.Commands()
	widgets := s.plugins.widgets()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Equal(s.info.PluginCommands, names) {
		s.info.PluginCommands = names
		s.broadcastLocked(event(proto.EventPluginCommandsChanged, proto.PluginCommands{Commands: nonNilJSONSlice(names)}))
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
		cards[i] = view.PluginCard{ID: c.ID, Title: c.Title, Text: c.Text, Spans: pluginSpans(c.Spans), Checklist: c.Checklist}
		for _, a := range c.Actions {
			row := view.PluginAction{ID: a.ID, Text: a.Text, Spans: pluginSpans(a.Spans), Label: a.Label}
			if a.Checkable {
				row.Checked = new(a.Checked)
				row.CanUncheck = a.CanUncheck
				row.DeleteActionID = a.DeleteActionID
			}
			cards[i].Actions = append(cards[i].Actions, row)
		}
	}
	return cards
}

// Dashboard updates are subscriber-only. The sidebar and plan placement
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

		items, footer := s.plugins.sidebar()
		placement := s.plugins.manager.PlanPlacement()
		s.mu.Lock()
		// daemon.info always returns the last published state. A peer that
		// connects during a burst receives the pending update after it.
		sidebarChanged := !reflect.DeepEqual(s.info.PluginSidebar, items) || !reflect.DeepEqual(s.info.PluginFooter, footer)
		planChanged := s.info.PlanPlacement != placement
		if sidebarChanged {
			s.info.PluginSidebar, s.info.PluginFooter = items, footer
			s.broadcastLocked(event(proto.EventPluginSidebarChanged, proto.PluginSidebar{Items: items, Footer: footer}))
		}
		if planChanged {
			s.info.PlanPlacement = placement
			s.broadcastLocked(event(proto.EventPluginPlanChanged, proto.PluginPlan{Placement: placement}))
		}
		s.mu.Unlock()
		if sidebarChanged || planChanged {
			cooldown = time.After(200 * time.Millisecond)
		}
	}
}

func (s *Server) runPlugin(p *peer, id uint64, run func(context.Context) (plugin.Result, error)) {
	select {
	case s.plugins.slots <- struct{}{}:
	default:
		p.reply(id, nil, problem(proto.CodeBusy, "too many pending plugin commands"))
		return
	}
	s.wg.Go(func() {
		defer func() { <-s.plugins.slots }()
		ctx, cancel := context.WithTimeout(p.ctx, 2*time.Second)
		defer cancel()
		r, err := run(ctx)
		out := proto.PluginRunResult{Notify: r.Notify, Editor: r.Editor}
		// The manager already rejected an invalid final panel before saving
		// state; decoding the same text here only projects the public fields.
		if err == nil && r.Panel != "" {
			out.Panel, err = decodePanel(r.Panel)
		}
		p.reply(id, out, err)
	})
}
