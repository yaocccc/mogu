package daemon

import (
	"context"
	"errors"
	"log"
	"slices"
	"sync/atomic"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/notify"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// The bridge is the only link between plugin VMs and daemon state. The
// manager sees neither a handle nor a peer, just bounded values and a wakeup.
type pluginBridge struct {
	manager      *plugin.Manager
	enabled      atomic.Bool
	cardsChanged chan struct{}
	slots        chan struct{}
}

func validatePlugins(cfg Config) error {
	if len(cfg.Plugins) != 0 && cfg.StateDir == "" {
		return errors.New("plugins require a state directory")
	}
	return plugin.ValidateIDs(cfg.Plugins)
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
	if err := b.manager.Reload(s.cfg.Plugins); err != nil {
		log.Printf("mogud: load plugins: %v", err)
	}
	b.enabled.Store(len(b.manager.IDs()) != 0)
	s.info.PluginCommands = b.manager.Commands()
	s.info.PluginSidebar = pluginCards(b.manager.Sidebar())
	s.info.PlanPlacement = b.manager.PlanPlacement()
}

func (s *Server) publishPluginCommands() {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := s.plugins.manager.Commands()
	if !slices.Equal(s.info.PluginCommands, names) {
		s.info.PluginCommands = names
		if names == nil {
			names = []string{}
		}
		s.broadcastLocked(event(proto.EventPluginCommandsChanged, proto.PluginCommands{Commands: names}))
	}
}

func (h *handle) sendNotice(e notify.Event) {
	s := h.s
	if s.plugins.enabled.Load() {
		s.plugins.manager.Emit(e.Event, map[string]string{"backend": e.Backend, "logicalId": e.Session.LogicalID})
	}
	h.turnNotifier().Send(e)
}

func pluginCards(src []plugin.Card) []view.PluginCard {
	cards := make([]view.PluginCard, len(src)) // empty replacements must encode as []
	for i, c := range src {
		cards[i] = view.PluginCard{ID: c.ID, Title: c.Title, Text: c.Text}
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

		items := pluginCards(s.plugins.manager.Sidebar())
		placement := s.plugins.manager.PlanPlacement()
		s.mu.Lock()
		// daemon.info always returns the last published state. A peer that
		// connects during a burst receives the pending update after it.
		sidebarChanged := !slices.Equal(s.info.PluginSidebar, items)
		planChanged := s.info.PlanPlacement != placement
		if sidebarChanged {
			s.info.PluginSidebar = items
			s.broadcastLocked(event(proto.EventPluginSidebarChanged, proto.PluginSidebar{Items: items}))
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

func (s *Server) runPlugin(p *peer, id uint64, v proto.PluginRunParams) {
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
		r, err := s.plugins.manager.Run(ctx, v.Name, v.Args)
		p.reply(id, proto.PluginRunResult{Notify: r.Notify, Editor: r.Editor}, err)
	})
}
