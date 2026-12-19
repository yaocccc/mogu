package daemon

import (
	"cmp"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

// The stream buffers one immutable run until acceptance. Only the published
// copy contributes to metadata. In particular, the writer's display queues
// are not the native queues used by admission, idle checks or settlement.
type routeLive struct {
	displayTurn  string
	frame        *driver.LiveFrame
	state        driver.StateUpdate
	pausePreview bool

	// A new run can start before the previous tail has a durable cursor.
	// Keep it provisional; neither it nor an ACK can advance stableN.
	prior        *driver.LiveFrame
	priorThrough string
	confirmed    int // current run messages already included in history
	shown        bool
	ids          map[string]liveBlock
}

type liveBlock struct {
	turn, id string
	native   string // original ID if a persisted response kept its display alias
	tool     string // confirmed tool call, independent of message order
}

// A frame's IDs are local to its display turn. Keep opaque, already unique
// IDs as-is. On reuse qualify the block by its actual display turn, never by
// an operation ID, message ordinal, or a guessed native ID.
func (l *routeLive) scopedFrame() *driver.LiveFrame {
	if l.frame == nil || l.displayTurn == "" {
		return l.frame
	}
	var out *driver.LiveFrame
	for i, v := range l.frame.Items {
		// A tool may already be durable before the overlay has an ordinal.
		savedTool := v.MessageIndex == 0 && v.ToolID != "" && l.ids[v.ID].tool == v.ToolID
		id := v.ID
		if v.ToolID == "" && v.Role != "tool" && id != "" {
			key := liveBlock{turn: l.displayTurn, id: id}
			for {
				if owner, ok := l.ids[id]; !ok || owner == key {
					break
				}
				id = l.displayTurn + ":" + id
			}
			l.ids[id] = key
		}
		if out == nil {
			if !savedTool && id == v.ID {
				continue
			}
			f := *l.frame
			f.Items = make([]session.Item, i, len(f.Items))
			copy(f.Items, l.frame.Items[:i])
			out = &f
		}
		if !savedTool {
			v.ID = id
			out.Items = append(out.Items, v)
		}
	}
	if out != nil && len(out.Items) == 0 && out.MessageCount == 0 {
		return nil
	}
	return cmp.Or(out, l.frame)
}

// Cumulative frames can replay a confirmed prefix. A zero ordinal is not
// covered by that prefix: a tool can start before its owning message.
func liveSuffix(f *driver.LiveFrame, skip int) *driver.LiveFrame {
	if f == nil || skip == 0 {
		return f
	}
	if skip > f.MessageCount {
		return nil
	}
	out := *f
	out.MessageCount -= skip
	out.Items = make([]session.Item, 0, len(f.Items))
	for _, v := range f.Items {
		if v.MessageIndex > 0 {
			if v.MessageIndex <= skip {
				continue
			}
			v.MessageIndex -= skip
		}
		out.Items = append(out.Items, v)
	}
	if out.MessageCount == 0 && len(out.Items) == 0 {
		return nil
	}
	return &out
}

func joinLive(prior, current *driver.LiveFrame) *driver.LiveFrame {
	if prior == nil {
		return current
	}
	if current == nil {
		return prior
	}
	out := *prior
	out.Title = cmp.Or(prior.Title, current.Title)
	out.MessageCount += current.MessageCount
	out.Items = make([]session.Item, len(prior.Items), len(prior.Items)+len(current.Items))
	copy(out.Items, prior.Items)
	for _, v := range current.Items {
		if v.MessageIndex > 0 {
			v.MessageIndex += prior.MessageCount
		}
		out.Items = append(out.Items, v)
	}
	return &out
}

func (l *routeLive) update(v *driver.StateUpdate) {
	if v == nil {
		return
	}
	s := &l.state
	s.Queue = cmp.Or(v.Queue, s.Queue)
	s.Compacting = cmp.Or(v.Compacting, s.Compacting)
	s.Working = cmp.Or(v.Working, s.Working)
	s.Model = cmp.Or(v.Model, s.Model)
	s.Thinking = cmp.Or(v.Thinking, s.Thinking)
	s.Stats = cmp.Or(v.Stats, s.Stats)
}

func (l *routeLive) project(m *proto.SessionMeta) {
	if l.frame != nil {
		m.MessageCount += l.frame.MessageCount
	}
	// Once settlement takes over, a later resume must not revive the preview.
	if m.QueuePaused || !m.Busy {
		l.pausePreview = false
	}
	m.QueuePaused = m.QueuePaused || l.pausePreview
	s := &l.state
	if q := s.Queue; q != nil {
		m.Steering, m.FollowUp = slices.Clone(q.Steering), slices.Clone(q.FollowUp)
	}
	if s.Compacting != nil {
		m.Compacting = m.Compacting || *s.Compacting
		if m.Compacting && m.Status == proto.StatusIdle {
			m.Status = proto.StatusWorking
		}
	}
	if s.Working != nil {
		m.Working = *s.Working
	}
	if s.Model != nil {
		m.Model = *s.Model
	}
	if s.Thinking != nil {
		m.Thinking = *s.Thinking
	}
	if s.Stats != nil {
		m.Stats = *s.Stats
	}
}

func (h *handle) liveUpdate(e driver.Event) {
	r := &h.routes
	if r.transition.Load() || e.Source.Epoch != r.epoch || e.Live != nil && e.Live.ParentToolID != "" {
		return
	}
	// Writer metadata can also arrive between runs, e.g. clearing a queue.
	if e.Live == nil && e.TurnID == "" && !r.unkeyedStarted {
		if e.Kind == driver.StateUpdated || e.Kind == driver.NameUpdated || e.Kind == driver.IdentityReady {
			r.live.update(e.State)
			if pending := r.stream.live; pending != nil {
				// Late acceptance must not resurrect an older queue.
				pending.update(e.State)
			}
			h.publish()
		}
		return
	}
	turn := e.TurnID
	if r.unkeyedStarted {
		turn = "" // Display IDs never identify unkeyed operations.
	}
	if !h.hasDisplayTurn(e.Source, turn) && r.sending == nil && !r.acceptedFor(r.writer, turn) {
		return
	}
	s := &r.stream
	if s.live == nil || s.source != e.Source || s.turn != turn || e.Kind == driver.TurnStarted || s.ended && r.unkeyedStarted {
		ids := r.live.ids
		if ids == nil {
			ids = make(map[string]liveBlock)
			for _, item := range h.state.Items[:r.stableN] {
				ids[item.ID] = liveBlock{tool: item.ToolID}
			}
		}
		*s = routeStream{source: e.Source, turn: turn, live: &routeLive{
			state: r.live.state, prior: r.live.frame, priorThrough: s.through, ids: ids,
		}}
	}
	if s.ended {
		return
	}
	if e.Live != nil {
		if s.live.displayTurn != "" && e.TurnID != s.live.displayTurn {
			return
		}
		s.live.displayTurn, s.live.frame = e.TurnID, liveSuffix(e.Live, s.live.confirmed)
	}
	s.live.update(e.State)
	// Diagnostics can be retried. Only a finished reply or turn can preview
	// a pause; settlement alone decides what happens to waiting inputs.
	if e.Kind == driver.MessageUpdated && e.Display != nil && e.Display.Finished {
		s.live.pausePreview = e.Display.Failed
	} else if e.Kind == driver.TurnEnded {
		s.live.pausePreview = e.State != nil && e.State.Failed
	}
	if h.canDisplay() {
		h.showLive(true)
	}
}

func (h *handle) showLive(publish bool) {
	r := &h.routes
	l := r.stream.live
	l.shown = true
	frame := joinLive(l.prior, l.scopedFrame())
	changed := r.live.frame != frame
	r.live = routeLive{state: l.state, frame: frame, ids: l.ids, pausePreview: l.pausePreview}
	if changed {
		h.replaceLiveTail(publish)
	} else if publish {
		h.publish()
	}
}

// Replace by block order, not ID. An updated tool may move, disappear or
// precede later assistant blocks. Never renumber the driver's immutable frame.
func (h *handle) replaceLiveTail(publish bool) {
	n := h.routes.stableN
	items := h.state.Items
	var rows []session.Item
	if f := h.routes.live.frame; f != nil {
		rows = f.Items
	}
	i := n
	for j, v := range rows {
		if v.MessageIndex > 0 {
			v.MessageIndex += h.state.MessageCount
		}
		if i < len(items) && items[i].Text == v.Text && items[i].Thinking == v.Thinking && sameNonText(&items[i], &v) {
			i++
			continue
		}
		if publish && j == len(rows)-1 && i+1 >= len(items) {
			h.publishStreamItem(i, v)
			return
		}
		if i < len(items) {
			h.detachStreamItems(i, max(0, n+len(rows)-len(items)))
		}
		h.state.Items = append(h.state.Items[:i], rows[j:]...)
		for k := i; k < len(h.state.Items); k++ {
			if h.state.Items[k].MessageIndex > 0 {
				h.state.Items[k].MessageIndex += h.state.MessageCount
			}
		}
		break
	}
	if end := n + len(rows); end < len(h.state.Items) {
		// A later append must not overwrite a captured, longer snapshot.
		h.state.Items = h.state.Items[:end:end]
	}
	if publish {
		h.publishAfter(session.ItemChange{Unchanged: items[:i]})
	}
}
