package daemon

import (
	"bytes"
	"cmp"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

// The stream buffers provisional fragments until acceptance. Only the
// published view contributes to metadata. Display queues cannot authorize
// admission or settlement; a conflict with a native receipt can block it.
type routeLive struct {
	displayTurn  string
	frame        *driver.LiveFrame
	state        driver.StateUpdate
	pausePreview bool
	snapshots    map[string]*backgroundTool
	reports      *liveChildReports // only reports awaiting turn acceptance

	shown  bool
	parts  []livePart
	ids    map[string]bool   // only retained display IDs
	native map[string]string // durable IDs; nonempty value restores an aliased ID
	tools  map[string]bool   // durable tool calls, independent of block ID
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
	s.Speed = cmp.Or(v.Speed, s.Speed)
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
	if m.Phase == proto.PhaseLive && s.Speed != nil {
		m.Speed = *s.Speed
	}
	if s.Stats != nil {
		m.Stats = *s.Stats
	}
}

// A native start can be unrelated to any submission. Only open a public
// display on an idle writer; never adopt a fragment awaiting acceptance.
func (h *handle) canObserveStart(e driver.Event) bool {
	r := &h.routes
	return e.Kind == driver.TurnStarted && e.TurnID == "" &&
		h.phase == proto.PhaseLive && !h.retired && !r.writeFenced() &&
		!r.nativeMutationPending && r.first == "" && !r.hasWork() && !r.hasDebt() &&
		r.settle == nil && len(r.pending) == 0 && (r.stream.live == nil || r.stream.ended() && r.stream.live.shown)
}

func (h *handle) liveUpdate(e driver.Event) {
	r := &h.routes
	if r.transition.Load() || e.Source.Epoch != r.epoch || e.Live != nil && e.Live.ParentToolID != "" {
		return
	}
	s := &r.stream
	if s.live != nil && s.live.owner == liveDetached && s.source == e.Source {
		return
	}
	if e.State != nil && e.State.Panel != nil {
		h.updatePanel(e.State.Panel)
		if e.Live == nil {
			return
		}
	}
	if e.Live == nil && e.State != nil && e.State.Snapshot != nil {
		h.liveSnapshot(e)
		return
	}
	owner := liveCorrelated
	if !r.unkeyedStarted && (h.observingRun() || h.canObserveStart(e)) {
		owner = liveObserved
	}
	// Writer metadata can also arrive between runs, e.g. clearing a queue.
	if e.Live == nil && e.TurnID == "" && !r.unkeyedStarted && owner != liveObserved {
		if e.Kind == driver.StateUpdated || e.Kind == driver.NameUpdated || e.Kind == driver.IdentityReady {
			r.live.update(e.State)
			if pending := s.live; pending != nil {
				// Late acceptance must not resurrect an older queue.
				pending.update(e.State)
			}
			h.publish()
		}
		return
	}
	turn := e.TurnID
	if r.unkeyedStarted || owner == liveObserved {
		turn = "" // Display IDs never identify unkeyed operations.
	}
	visible := owner == liveObserved || h.hasDisplayTurn(e.Source, turn)
	if !visible && r.sending == nil && !r.acceptedFor(r.writer, turn) {
		return
	}
	if s.live == nil || s.source != e.Source || s.turn != turn || e.Kind == driver.TurnStarted || s.ended() && r.unkeyedStarted {
		// Only another start of this still-open send can inherit a private
		// fragment. A new execution starts from the published tail.
		l := r.live
		if s.live != nil && s.live.owner == owner && !s.ended() && s.source == e.Source && s.turn == turn {
			l = s.live.routeLive
		}
		l.start(h.state.Items[:r.stableN], h.state.MessageCount, !visible && l.shown)
		*s = routeStream{source: e.Source, turn: turn, live: &liveProjection{routeLive: l, owner: owner}}
	}
	if s.ended() || s.live.owner != owner {
		return
	}
	if e.Live != nil {
		if s.live.displayTurn != "" && e.TurnID != s.live.displayTurn {
			return
		}
		s.live.displayTurn = e.TurnID
		s.live.setFrame(e.Live, h.state.MessageCount)
		if owner == liveCorrelated && e.Kind == driver.ToolUpdated && e.State != nil && e.State.Snapshot != nil {
			s.live.registerSnapshot(e)
		}
	}
	if e.Report != nil {
		if owner == liveObserved {
			// A reused ID must not inherit an earlier call's recording access.
			delete(s.live.snapshots, e.Report.ToolID)
			delete(h.childReports.grants, e.Report.ToolID)
			delete(h.childReports.names, e.Report.ToolID)
		} else {
			h.recordLiveReport(&s.live.routeLive, e)
		}
	}
	s.live.update(e.State)
	// Diagnostics can be retried. Only a finished reply or turn can preview
	// a pause; settlement alone decides what happens to waiting inputs.
	if e.Kind == driver.MessageUpdated && e.Display != nil && e.Display.Finished {
		s.live.pausePreview = e.Display.Failed
	} else if e.Kind == driver.TurnEnded {
		s.live.pausePreview = e.State != nil && e.State.Failed
	}
	// finishDisplay publishes the final working line and idle edge together.
	if owner == liveObserved && e.Kind == driver.TurnEnded {
		return
	}
	if visible && h.ownsDisplay() {
		h.showLive(true)
	}
}

func (h *handle) updatePanel(u *driver.PanelUpdate) {
	switch u.Kind {
	case "status":
		if h.statuses == nil {
			h.statuses = map[string]string{}
		}
		if u.Text == "" {
			delete(h.statuses, u.Key)
		} else {
			h.statuses[u.Key] = u.Text
		}
	case "widget":
		w := proto.Widget{Key: u.Key, Lines: u.Lines, Placement: u.Placement}
		i := slices.IndexFunc(h.widgets, func(v proto.Widget) bool { return v.Key == w.Key })
		if w.Lines == nil {
			if i >= 0 {
				h.widgets = slices.Delete(h.widgets, i, i+1)
			}
		} else if i < 0 {
			h.widgets = append(h.widgets, w)
		} else {
			h.widgets[i] = w
		}
	case "notice":
		h.emit(proto.EventSessionNotify, proto.Notify{Session: h.id, Level: u.Level, Message: u.Text, Code: u.Code, Params: u.Params})
		return
	case "editor":
		h.emit(proto.EventSessionEditor, proto.EditorText{Session: h.id, Text: u.Text})
		return
	default:
		return
	}
	h.publish()
}

func (h *handle) showLive(publish bool) {
	r := &h.routes
	l := &r.stream.live.routeLive
	if r.stream.live.owner == liveCorrelated {
		h.commitLiveReports(l)
	}
	l.shown = true
	changed := r.live.frame != l.frame
	r.live = *l
	// Preserve receipt projection across live frames and history handoff.
	// Recording updates require an independently authenticated live report.
	h.toolUpdates = l.snapshots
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
		// Keep the common-prefix fast path for subsequent text deltas. The
		// frame itself stays raw so native history can still match it.
		if t := h.toolUpdates[v.ToolID]; t != nil && t.epoch == h.routes.epoch && t.details != nil && bytes.Equal(t.base, v.Details) {
			v.Details = t.details
		}
		if i < len(items) && items[i].Text == v.Text && items[i].Thinking == v.Thinking && sameNonText(&items[i], &v) {
			i++
			continue
		}
		if publish && j == len(rows)-1 && i+1 >= len(items) && h.toolUpdates[v.ToolID] == nil {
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
		h.projectBackgroundTools()
		h.publishAfter(session.ItemChange{Unchanged: items[:i]})
	}
}
