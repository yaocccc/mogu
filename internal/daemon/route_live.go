package daemon

import (
	"cmp"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/daemon/transcript"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
)

// The stream buffers provisional fragments until acceptance. Only the
// published view contributes to metadata.
type routeLive struct {
	displayTurn string
	frame       *driver.LiveFrame
	state       driver.StateUpdate

	shown  bool
	parts  []livePart
	ids    map[string]bool   // only retained display IDs
	native map[string]string // durable IDs; nonempty value restores an aliased ID
	tools  map[string]bool   // durable tool calls, independent of block ID
}

func (l *routeLive) compacting() bool {
	return l.state.Compacting != nil && *l.state.Compacting
}

func (l *routeLive) update(v *driver.StateUpdate) {
	if v == nil {
		return
	}
	s := &l.state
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
	s := &l.state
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
		!r.mutating() && !r.inFlight() && !r.hasDebt() &&
		r.settle == nil && len(r.pending) == 0 && (r.stream.live == nil || r.stream.ended() && r.stream.live.shown)
}

func (h *handle) liveUpdate(e driver.Event) {
	r := &h.routes
	if r.mutating() || e.Source.Epoch != r.epoch || e.Live != nil && e.Live.ParentToolID != "" {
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
	owner := liveCorrelated
	if !r.unkeyedStarted && (h.observingRun() || h.canObserveStart(e)) {
		owner = liveObserved
	}
	// Writer metadata can also arrive between runs.
	if e.Live == nil && e.TurnID == "" && !r.unkeyedStarted && owner != liveObserved {
		if e.Kind == driver.StateUpdated || e.Kind == driver.NameUpdated || e.Kind == driver.IdentityReady {
			if e.Usage != nil && h.hasDisplayRequest(e.Source, e.OperationID) {
				if r.sending != nil && r.sending.op.ID == e.OperationID && r.sending.dispatch == dispatchAwaitReceipt {
					r.earlyUsage = new(e)
				} else {
					h.applyRequestUsage(e.Usage)
				}
			}
			r.live.update(e.State)
			if pending := s.live; pending != nil {
				// Keep metadata current if acceptance arrives late.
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
	reqOp := ""
	if e.OperationID != "" && h.hasDisplayRequest(e.Source, e.OperationID) {
		reqOp = e.OperationID
		owner = liveCorrelated
	}
	visible := owner == liveObserved || reqOp != "" || h.hasDisplayTurn(e.Source, turn)
	if !visible && r.sending == nil && !r.acceptedFor(r.writer, turn) {
		return
	}
	if s.live == nil || s.source != e.Source || s.turn != turn || s.op != reqOp || e.Kind == driver.TurnStarted || s.ended() && r.unkeyedStarted {
		// Only another start of this still-open send can inherit a private
		// fragment. A new execution starts from the published tail.
		l := r.live
		retry := s.live != nil && s.live.owner == owner && !s.ended() && s.source == e.Source && s.turn == turn && s.op == reqOp
		if retry {
			l = s.live.routeLive
		}
		l.start(h.state.Items[:r.stableN], h.state.MessageCount, !visible && l.shown)
		l.current().sameSend = retry
		l.current().request = reqOp != ""
		*s = routeStream{source: e.Source, turn: turn, op: reqOp, live: &liveProjection{routeLive: l, owner: owner}}
	}
	if s.ended() || s.live.owner != owner {
		return
	}
	if e.Live != nil {
		if s.op == "" && s.live.displayTurn != "" && e.TurnID != s.live.displayTurn {
			return
		}
		s.live.displayTurn = e.TurnID
		s.live.setFrame(e.Live, h.state.MessageCount, h.quiet.reports)
	}
	s.live.update(e.State)
	// finishDisplay publishes the final working line and idle edge together.
	if owner == liveObserved && e.Kind == driver.TurnEnded {
		return
	}
	if visible && h.ownsDisplay() {
		h.showLive(true, e.Live)
	}
}

func (h *handle) updatePanel(u *driver.PanelUpdate) {
	switch u.Kind {
	case "notice":
		h.emit(proto.EventSessionNotify, proto.Notify{Session: h.id, Level: u.Level, Message: u.Text, Code: u.Code, Params: u.Params})
	case "editor":
		h.emit(proto.EventSessionEditor, proto.EditorText{Session: h.id, Text: u.Text})
	default:
		if h.interaction.updatePanel(u) {
			h.publish()
		}
	}
}

func (h *handle) showLive(publish bool, incoming *driver.LiveFrame) {
	r := &h.routes
	l := &r.stream.live.routeLive
	l.shown = true
	changed := r.live.frame != l.frame
	r.live = *l
	if changed {
		h.replaceLiveTail(publish, incoming)
	} else if publish {
		h.publish()
	}
}

// A result can arrive in a later window than its call. Keep the original
// card and ordinal, without changing past snapshots or the writer's frame.
func (h *handle) rolledPrefix(f, incoming *driver.LiveFrame) (int, []session.Item) {
	end := h.routes.stableN
	if f.WindowStart <= 1 {
		return end, f.Items
	}
	// The update that overflowed the actor's budget may itself have
	// been evicted. Fold it from the bounded input, not just the suffix.
	var tools map[string]*session.Item
	for _, frame := range []*driver.LiveFrame{f, incoming} {
		if frame == nil {
			continue
		}
		// Retained fragments may still contain a folded result from an
		// earlier turn. The latest input wins if it updates that card.
		for i := range frame.Items {
			if id := frame.Items[i].ToolID; id != "" {
				maputil.Put(&tools, id, &frame.Items[i])
			}
		}
	}
	through := h.state.MessageCount + f.WindowStart - 1
	folded := false
	size := 0
	for ; end < len(h.state.Items); end++ {
		prev := &h.state.Items[end]
		if prev.MessageIndex == 0 || prev.MessageIndex > through {
			break
		}
		size += liveItemBytes(*prev)
		update := tools[prev.ToolID]
		if update == nil {
			continue
		}
		next := *update
		next.ID, next.ToolName = prev.ID, cmp.Or(next.ToolName, prev.ToolName)
		merged := *prev
		if session.ApplyToolUpdate(&merged, next) && (merged.Text != prev.Text || merged.Thinking != prev.Thinking || !sameNonText(&merged, prev)) {
			size += liveItemBytes(merged) - liveItemBytes(*prev)
			h.cloneStreamItems()
			h.state.Items[end] = merged
		}
		tools[prev.ToolID] = nil
		folded = true
	}
	if size > liveTailBytes || end-h.routes.stableN > liveScrollRows {
		end = h.trimScrollback(end, size)
	}
	if !folded {
		return end, f.Items
	}
	return end, slices.DeleteFunc(slices.Clone(f.Items), func(v session.Item) bool {
		update, found := tools[v.ToolID]
		return found && update == nil
	})
}

// Prefer keeping the conversation and the tool cards over bulky results.
// If even that cannot fit, discard the oldest non-user rows first. Native
// history replaces this provisional projection at handoff.
func (h *handle) trimScrollback(end, size int) int {
	h.cloneStreamItems()
	start := h.routes.stableN
	items := h.state.Items[start:end]
	for i := range items {
		if size <= liveTailBytes {
			break
		}
		v := &items[i]
		if v.Role != "tool" || v.Running || liveItemBytes(*v) <= 4096 {
			continue
		}
		size -= liveItemBytes(*v)
		v.Text = transcript.Prefix(previewSource(v.Text), 1024) + "\n[output truncated]"
		v.Details, v.Images, v.Display = nil, nil, nil
		if len(v.Arguments) > 4096 {
			v.Arguments = nil
		}
		size += liveItemBytes(*v)
	}
	for _, includeUsers := range []bool{false, true} {
		over := len(items) - liveScrollRows
		if size <= liveTailBytes && over <= 0 {
			break
		}
		items = slices.DeleteFunc(items, func(v session.Item) bool {
			if size <= liveTailBytes && over <= 0 || !includeUsers && v.Role == "user" {
				return false
			}
			over--
			size -= liveItemBytes(v)
			return true
		})
	}
	return start + len(items)
}

// Replace by block order, not ID. An updated tool may move, disappear or
// precede later assistant blocks. Never renumber the driver's immutable frame.
func (h *handle) replaceLiveTail(publish bool, incoming *driver.LiveFrame) {
	n := h.routes.stableN
	var rows []session.Item
	if f := h.routes.live.frame; f != nil {
		// Earlier blocks stay in the paged transcript, not in the mutable
		// frame. Only verified native history can advance stableN.
		n, rows = h.rolledPrefix(f, incoming)
	}
	items := h.state.Items
	i := n
	for j, v := range rows {
		if v.MessageIndex > 0 {
			v.MessageIndex += h.state.MessageCount
		}
		if i < len(items) && items[i].Text == v.Text && items[i].Thinking == v.Thinking && sameNonText(&items[i], &v) {
			i++
			continue
		}
		if i < len(items) {
			h.cloneStreamItems()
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
		h.publish()
	}
}
