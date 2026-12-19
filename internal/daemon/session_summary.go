package daemon

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func (b *pluginBridge) wakeSummaries() {
	select {
	case b.summaryChanged <- struct{}{}:
	default:
	}
}

// A pending wakeup during the cooldown guarantees a trailing invalidation.
// Neither the dashboard nor any session data participates in this broadcast.
func (s *Server) watchPluginSummaries() {
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.plugins.summaryChanged:
			s.broadcast(proto.EventPluginsSummaryChanged, struct{}{})
		}
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// Like session.toolView, bypass native request routing and the writer idle clock.
func (s *Server) sessionSummary(p *peer, f proto.Frame) error {
	var v proto.SessionSummaryParams
	if len(f.Params) > 32<<10 || decode(f.Params, &v) != nil || v.Session == "" || v.BindingEpoch == nil {
		return problem(proto.CodeBadRequest, "invalid session summary parameters")
	}
	h := s.lookupHandle(v.Session)
	missing := problem(proto.CodeNotFound, "session summary not found")
	if h == nil {
		return missing
	}
	generation, registered := s.plugins.manager.SummaryStamp()
	id := f.ID
	s.withPluginSlot(p, id, pluginReadBudget, func(ctx context.Context) {
		capture := h.pluginSessionCapture(ctx, p, *v.BindingEpoch, plugin.SnapshotSession)
		before, ok := capturePlugin(ctx, h, capture)
		if !ok || before.snap.Revision == 0 {
			p.reply(id, nil, missing)
			return
		}
		cards := []view.PluginCard{}
		if registered {
			var err error
			cards, err = s.summaryCards(ctx, before, generation)
			if err != nil {
				p.reply(id, nil, problem(proto.CodeUnavailable, "session summary unavailable"))
				return
			}
		}
		// Encode off actor. Order the enqueue with unsubscribe, rebinding and
		// registry publication. Only identity must survive a streaming update;
		// the result carries the revision that was actually evaluated.
		msg := replyMessage(id, proto.SessionSummaryResult{Revision: before.snap.Revision, Cards: cards}, nil)
		var once sync.Once // the deadline can race a final actor job already in progress
		capturePlugin(ctx, h, func() bool {
			after := capture()
			s.mu.Lock()
			defer s.mu.Unlock()
			if after.snap.Revision != 0 && before.stamp.sessionIdentity == after.stamp.sessionIdentity &&
				s.handles[h.id] == h {
				s.plugins.manager.WithRegistry(generation, func() {
					if ctx.Err() == nil && s.ctx.Err() == nil {
						once.Do(func() { p.send(msg) })
					}
				})
			}
			return true
		})
		once.Do(func() { p.reply(id, nil, missing) })
	})
	return nil
}

func (s *Server) summaryCards(ctx context.Context, r sessionRead, generation uint64) ([]view.PluginCard, error) {
	raw, err := r.aggregate(ctx)
	if err != nil {
		return nil, err
	}
	summaries, err := s.plugins.manager.Summaries(ctx, r.stamp.logical, raw)
	if err != nil {
		return nil, err
	}
	// Never evaluate a retired source with a different set of transcript redactions.
	var registry *toolview.Registry
	if !s.plugins.manager.WithRegistry(generation, func() { registry = s.plugins.toolViews() }) {
		return nil, errors.New("plugin registry changed")
	}
	// Sources see the same bounded suffix as the stats, only in the host.
	items := r.snap.Items[max(0, len(r.snap.Items)-sessionStatsItemLimit):]
	cards := make([]view.PluginCard, 0, len(summaries))
	// Charge the escaped wire form, including fallback text and source blocks.
	remaining := (256 << 10) - len(marshal(proto.SessionSummaryResult{Revision: r.snap.Revision, Cards: cards}))
	for _, summary := range summaries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var card view.PluginCard
		if summary.Source == nil {
			card = pluginCard(summary.Card)
		} else if t, ok := summary.Source.(*toolview.Template); ok {
			card = view.PluginCard{ID: summary.ID, Title: summary.Title, Blocks: registry.Summary(t, r.stamp.key.Kind, items)}
		}
		if len(card.Blocks) == 0 {
			continue
		}
		size := len(marshal(card))
		if size == 0 {
			continue
		}
		if len(cards) != 0 {
			size++ // comma
		}
		if size <= remaining {
			cards = append(cards, card)
			remaining -= size
		}
	}
	return cards, nil
}
