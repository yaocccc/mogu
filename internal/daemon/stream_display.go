package daemon

import (
	"cmp"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// routeDisplay owns streaming display buffers, cached advisory presentation
// verdicts and the local display-alias flag for one session actor.
type routeDisplay struct {
	stream       routeStream
	live         routeLive
	presentation presentationCache
	aliased      atomic.Bool // also read by the background title job
}

type streamTerminal uint8

const (
	streamOpen streamTerminal = iota
	streamEnded
	streamReplayed
)

func (s *routeStream) ended() bool { return s.terminal != streamOpen }

func (s *routeStream) end() {
	if !s.ended() {
		s.terminal = streamEnded
	}
}

// A live projection belongs to a send (possibly awaiting its receipt) or
// to an unsolicited run. Exit detaches the partial without granting either
// authority. Turn end changes only streamTerminal: a late ACK can still replay.
type liveOwner uint8

const (
	liveDetached liveOwner = iota
	liveCorrelated
	liveObserved
)

type liveProjection struct {
	routeLive
	owner liveOwner
}

// Latest bounded typed updates, never raw envelopes or a durable transcript.
// Notifications can run ahead of the correlated ACK.
type routeStream struct {
	live           *liveProjection // nil for event-only projection
	fingerprint    string
	through        string
	terminal       streamTerminal
	source         driver.Source
	turn, op       string
	rows           []driver.Event
	bytes          int
	model          string
	tokens, window *int
	input, output  *int
	modelCalls     int
	outputChars    int
}

const (
	streamRows  = 256
	streamBytes = 4 << 20
)

// Make space in the provisional tail. Trim several rows at a time to avoid
// resetting a paged subscriber on every new item. Prefer keeping user input
// and tools still running. Native history replaces this window at settlement.
func (h *handle) trimStream(id string, cost int, adding bool) {
	s := &h.routes.stream
	remove := 0
	if adding && len(s.rows) >= streamRows {
		remove = streamRows / 4
	}
	dropped := make(map[string]bool)
	for _, force := range []bool{false, true} {
		s.rows = slices.DeleteFunc(s.rows, func(row driver.Event) bool {
			if row.ItemID == id || remove <= 0 && s.bytes+cost <= streamBytes {
				return false
			}
			if !force && (row.Kind == driver.UserUpdated || row.Kind == driver.ToolUpdated && !row.Display.Finished) {
				return false
			}
			dropped[row.ItemID] = true
			s.bytes -= displayBytes(row)
			remove--
			return true
		})
		if (!adding || len(s.rows) < streamRows) && s.bytes+cost <= streamBytes {
			break
		}
		remove = 1 // only displace protected items as needed
	}
	if !h.canDisplay() {
		return
	}
	// Never remove a verified item, even if its ID is also in a replay.
	items := h.state.Items
	for i := h.routes.stableN; i < len(items); i++ {
		if items[i].MessageIndex != 0 || !dropped[items[i].ID] {
			continue
		}
		h.detachStreamItems(i, 0)
		tail := slices.DeleteFunc(h.state.Items[i:], func(it session.Item) bool {
			return it.MessageIndex == 0 && dropped[it.ID]
		})
		h.state.Items = h.state.Items[:i+len(tail)]
		break
	}
}

// Start only after a correlated acceptance. Steers share the original
// turn's clock. Native frames supply their own working line.
func (h *handle) beginRouteWork(turn string) {
	w := h.routes.writer
	if w == nil || !backend.ProjectionFor(w.Source().Key.Kind).TurnProgress || turn == "" || len(h.routes.turns[turn]) != 1 {
		return
	}
	// Display the effort accepted for this turn, not any client’s next choice.
	h.state.Thinking = h.routes.activeThinking
	h.working.Reset()
	h.working.Active, h.working.Present = true, true
	h.working.Started, h.working.Turn = time.Now(), 1
}

func (h *handle) beginRequestWork() {
	w := h.routes.writer
	if w == nil || !backend.ProjectionFor(w.Source().Key.Kind).TurnProgress {
		return
	}
	h.state.Thinking = h.routes.activeThinking
	h.working.Reset()
	h.working.Active, h.working.Present = true, true
	h.working.Started, h.working.Turn = time.Now(), 1
}

func (h *handle) endRouteWork() {
	if w := h.routes.writer; w != nil && backend.ProjectionFor(w.Source().Key.Kind).TurnProgress && h.working.Active {
		h.working.Active = false
		h.working.Ended = time.Now()
	}
}

func displayBytes(e driver.Event) int {
	n := len(e.Text) + len(e.Display.Command) + len(e.Display.Arguments) + len(e.Display.Details)
	for _, im := range e.Display.Images {
		n += len(im.Data)
	}
	return n
}

func (h *handle) displayUpdate(w *execution.Session, e driver.Event) {
	if w.Source() != e.Source || h.routes.writer != w {
		return
	}
	if e.Live != nil || e.State != nil {
		h.liveUpdate(e)
		return
	}
	if e.TurnID == "" {
		return
	}
	if !h.hasDisplayTurn(e.Source, e.TurnID) && h.routes.sending == nil {
		// A native ACK can precede a successful receipt write. Buffer only
		// that turn; trackAccepted still grants display after the retry.
		if !h.routes.acceptedFor(w, e.TurnID) {
			return
		}
	}
	s := &h.routes.stream
	if s.turn != e.TurnID || s.source != e.Source {
		*s = routeStream{source: e.Source, turn: e.TurnID}
	}
	d := e.Display
	switch e.Kind {
	case driver.StatsUpdated:
		s.model = cmp.Or(d.Model, s.model)
		if d.ContextTokens != nil {
			s.tokens, s.window = d.ContextTokens, d.ContextWindow
		}
		s.input = cmp.Or(d.InputTokens, s.input)
		s.output = cmp.Or(d.OutputTokens, s.output)
		s.modelCalls = max(s.modelCalls, d.ModelCalls)
	case driver.UserUpdated, driver.MessageUpdated, driver.ToolUpdated:
		if e.ItemID == "" || e.Kind == driver.ToolUpdated && d.ToolName == "" {
			return
		}
		matches := func(prior driver.Event) bool { return e.ItemID == prior.ItemID }
		i := slices.IndexFunc(s.rows, matches)
		size := displayBytes(e)
		cost := size
		if i >= 0 {
			if e.Kind != s.rows[i].Kind {
				return
			}
			cost -= displayBytes(s.rows[i])
		}
		if s.bytes+cost > streamBytes || i < 0 && len(s.rows) >= streamRows {
			if size > streamBytes {
				return
			}
			h.trimStream(e.ItemID, cost, i < 0)
			if i >= 0 {
				i = slices.IndexFunc(s.rows, matches)
			}
		}
		// Before native usage arrives, estimate only visible assistant text.
		// Count the added suffix on deltas and replace the old contribution
		// when a final message corrects a streamed preview.
		if e.Kind == driver.MessageUpdated && s.output == nil && backend.ProjectionFor(e.Source.Key.Kind).TurnProgress {
			var old string
			if i >= 0 {
				old = s.rows[i].Text
			}
			if added, ok := strings.CutPrefix(e.Text, old); ok {
				s.outputChars += utf8.RuneCountInString(added)
			} else {
				s.outputChars += utf8.RuneCountInString(e.Text) - utf8.RuneCountInString(old)
			}
		}
		s.bytes += cost
		if i < 0 {
			s.rows = append(s.rows, e)
		} else {
			s.rows[i] = e
		}
	default:
		return
	}
	if h.canDisplay() {
		if e.Kind == driver.StatsUpdated || e.Kind == driver.MessageUpdated {
			h.streamStats()
		}
		if e.Kind != driver.StatsUpdated {
			if i, v := h.streamItem(e); i >= 0 {
				h.publishStreamItem(i, v)
				return
			}
		}
		h.publish()
	}
}

func (h *handle) hasDisplayRequest(src driver.Source, op string) bool {
	r := &h.routes
	return op != "" && r.writer != nil && r.writer.Source() == src && r.epoch == src.Epoch && r.activeRequestOp(r.writer) == op
}

func (h *handle) hasDisplayTurn(src driver.Source, turn string) bool {
	r := &h.routes
	if r.writer == nil || r.writer.Source() != src || r.epoch != src.Epoch || len(r.turns[turn]) == 0 {
		return false
	}
	return turn != "" || r.writer.ExecutionPolicy().UnkeyedTurns && r.unkeyedStarted
}

// The lifecycle edge can keep the writer busy without granting a turn.
func (h *handle) observingRun() bool {
	s := &h.routes.stream
	return s.live != nil && s.live.owner == liveObserved && !s.ended() && h.ownsDisplay()
}

func (h *handle) canDisplay() bool {
	s := &h.routes.stream
	return h.ownsDisplay() && (h.hasDisplayTurn(s.source, s.turn) || h.hasDisplayRequest(s.source, s.op))
}
func (h *handle) ownsDisplay() bool {
	s := &h.routes.stream
	if s.live != nil && s.live.owner == liveDetached {
		return false
	}
	return (s.turn != "" || s.op != "" || s.live != nil) && h.routes.writer != nil && s.source == h.routes.writer.Source() &&
		s.source.Epoch == h.routes.epoch && !h.routes.mutating()
}

// A fast turn can settle before its submit reply. Drop provisional rows
// immediately, but retain counters until the source and turn pass replayDisplay's gate.
func (h *handle) finishDisplay(ev driver.Event) {
	s := &h.routes.stream
	if s.live != nil && s.source == ev.Source {
		if s.live.owner != liveCorrelated && !h.ownsDisplay() {
			return
		}
		switch ev.Kind {
		case driver.TurnEnded:
			if ev.TurnID == s.turn && (s.op == "" || ev.OperationID == s.op) {
				s.end()
				if s.live.owner == liveObserved {
					s.live.stopWorking()
					h.showLive(false)
				}
				s.live.current().interrupted = ev.Outcome == driver.TurnInterrupted
				h.stopLiveFrames(true)
			}
		case driver.HistoryStable:
			if s.ended() && (s.op == "" && ev.TurnID == s.live.displayTurn || s.op != "" && ev.OperationID == s.op) {
				s.through = ev.ItemID
				s.live.current().through = ev.ItemID
			}
		}
		return
	}
	if s.turn != ev.TurnID || s.source != ev.Source {
		return
	}
	projection := backend.ProjectionFor(s.source.Key.Kind)
	if s.tokens != nil && projection.LiveContext {
		// The ACK can also fall between HistoryStable and TurnEnded. Keep
		// both edges on the deferred path once either has been buffered.
		deferred := !h.canDisplay() || s.through != "" || s.ended()
		switch ev.Kind {
		case driver.HistoryStable:
			s.fingerprint, s.through = ev.HistoryFingerprint, ev.ItemID
		case driver.TurnEnded:
			s.end()
		}
		if deferred {
			s.rows, s.bytes = nil, 0
			h.replayDisplay()
			return
		}
		h.streamStats()
	}
	*s = routeStream{}
}

func (h *handle) replayDisplay() {
	if !h.ownsDisplay() {
		return
	}
	s := &h.routes.stream
	if s.live != nil {
		if s.live.owner != liveCorrelated {
			return
		}
		// An unkeyed end closes the start gate even if acceptance is
		// still pending. Only that send's saved end can reopen it.
		_, early := h.routes.earlyEnd[s.turn]
		if h.canDisplay() || s.ended() && early && len(h.routes.turns[s.turn]) > 0 {
			h.showLive(false)
		}
		return
	}
	if h.hasDisplayTurn(s.source, s.turn) {
		h.streamStats()
		stable := min(h.routes.stableN, len(h.state.Items))
		var tailIdx map[string]int
		if len(h.state.Items)-stable > 8 && len(s.rows) > 1 {
			tailIdx = make(map[string]int, len(h.state.Items)-stable)
			for idx := stable; idx < len(h.state.Items); idx++ {
				tailIdx[h.state.Items[idx].ID] = idx
			}
		}
		for n, e := range s.rows {
			i, v := h.streamItemWithIndex(e, tailIdx)
			if i < 0 {
				continue
			}
			if i == len(h.state.Items) {
				if i == cap(h.state.Items) {
					h.state.Items = slices.Grow(h.state.Items, len(s.rows)-n)
				}
				h.state.Items = append(h.state.Items, v)
				if tailIdx != nil {
					tailIdx[v.ID] = i
				}
				continue
			}
			prev := &h.state.Items[i]
			if prev.Text == v.Text && prev.Thinking == v.Thinking && sameNonText(prev, &v) {
				continue
			}
			if !h.prepareInPlace(i, h.state.Items) {
				h.detachStreamItems(i, len(s.rows)-n-1)
			}
			h.state.Items[i] = v
		}
		if s.terminal == streamEnded {
			s.terminal = streamReplayed
		}
	}
	// ACK and history readback can arrive in either order. Settlement may
	// already have removed the accepted turn when its projection arrives.
	if s.terminal == streamReplayed && s.through != "" && h.routes.tail == s.through {
		*s = routeStream{}
	}
}

func (h *handle) streamStats() {
	s := &h.routes.stream
	if h.working.Active && backend.ProjectionFor(s.source.Key.Kind).TurnProgress {
		// Replaying the buffered stream must not count any call twice.
		h.working.Turn = max(1, s.modelCalls)
		if s.input != nil {
			h.working.Input = float64(*s.input)
		}
		if s.output != nil {
			h.working.Output = float64(*s.output)
		} else {
			h.working.Output = float64((s.outputChars + 3) / 4)
		}
	}
	if s.model != "" {
		h.state.Model = session.ModelInfo{ID: s.model, Name: s.model}
	}
	if s.tokens != nil {
		window := 0
		if s.window != nil {
			window = *s.window
		}
		setContextUsage(&h.state.Stats, *s.tokens, window)
		if s.fingerprint != "" {
			h.s.contexts.remember(s.source.Key, s.fingerprint, *s.tokens, window)
			s.fingerprint = ""
		}
	}
}

func (h *handle) hasStableID(items []session.Item, id string) bool {
	n := min(h.routes.stableN, len(items))
	if n == 0 {
		return false
	}
	if n <= 32 {
		for i := n - 1; i >= 0; i-- {
			if items[i].ID == id {
				return true
			}
		}
		return false
	}
	r := &h.routes
	if r.stableIDBase != &items[0] || r.stableIDLen != n || r.stableIDs == nil {
		m := make(map[string]struct{}, n)
		for i := range n {
			m[items[i].ID] = struct{}{}
		}
		r.stableIDBase, r.stableIDLen, r.stableIDs = &items[0], n, m
	}
	_, ok := r.stableIDs[id]
	return ok
}

// streamIndex locates id in the provisional tail, or returns -1 if id already
// belongs to the verified prefix and len(items) if id is new.
func (h *handle) streamIndex(id string, tailIdx map[string]int) int {
	items := h.state.Items
	stable := min(h.routes.stableN, len(items))
	if tailIdx != nil {
		if idx, ok := tailIdx[id]; ok {
			return idx
		}
	} else {
		for j := len(items) - 1; j >= stable; j-- {
			if items[j].ID == id {
				return j
			}
		}
	}
	if h.hasStableID(items, id) {
		return -1
	}
	return len(items)
}

// A negative index rejects the row; len(Items) appends a new one.
func (h *handle) streamItem(e driver.Event) (int, session.Item) {
	return h.streamItemWithIndex(e, nil)
}

func (h *handle) streamItemWithIndex(e driver.Event, tailIdx map[string]int) (int, session.Item) {
	v := session.Item{ID: e.ItemID, Role: "assistant", Text: e.Text}
	if e.Kind == driver.UserUpdated {
		v.Role = "user"
		for _, im := range e.Display.Images {
			v.Images = append(v.Images, session.Image{MimeType: im.MIMEType, Data: im.Data})
		}
	}
	if e.Kind == driver.ToolUpdated {
		d := e.Display
		v.Role, v.ToolName, v.ToolID = "tool", d.ToolName, e.ItemID
		v.Arguments, v.Details = d.Arguments, d.Details
		if d.DisplayOnly {
			v.ToolID = ""
		}
		v.Running, v.HasResult, v.Error = !d.Finished, d.Finished, d.Failed
		if d.Command != "" {
			v.Arguments = marshal(map[string]string{"command": d.Command})
		}
	}
	items := h.state.Items
	i := h.streamIndex(v.ID, tailIdx)
	if i < 0 || i == len(items) {
		return i, v
	}
	prev := &items[i]
	if prev.Role != v.Role || prev.ToolID != v.ToolID {
		return -1, v
	}
	v.MessageIndex = prev.MessageIndex
	if v.Arguments == nil {
		v.Arguments = prev.Arguments
	}
	return i, v
}

// Deferred edits need the original projection for diffItems. Once detached,
// the rest of a replay can write directly, including any new rows.
func (h *handle) detachStreamItems(i, extra int) {
	items, old := h.state.Items, h.snapshot.Items
	if i < len(old) && &items[0] == &old[0] {
		h.state.Items = make([]session.Item, len(items), len(items)+extra)
		copy(h.state.Items, items)
		h.restorePending()
	}
}

func (h *handle) publishStreamItem(i int, v session.Item) {
	items, old := h.state.Items, h.snapshot.Items
	change := session.ItemChange{Unchanged: items[:i]}
	if i == len(items) {
		h.state.Items = append(items, v)
	} else if h.pendingPrev == nil && !h.snapshotShared && len(items) == len(old) && &items[0] == &old[0] {
		// Only the actor sees this projection. Preserve the changed slot
		// for the patch rather than copying the entire transcript.
		prev := items[i]
		items[i] = v
		change.Previous = &prev
	} else if h.prepareInPlace(i, items) {
		items[i] = v
	} else {
		h.detachStreamItems(i, 0)
		h.state.Items[i] = v
	}
	h.publishAfter(change)
}
